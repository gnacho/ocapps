#!/usr/bin/env bash
# ocapps-update - update the ocapps binary from its GitHub releases, with a
# backup of the databases and an automatic way back.
#
# Usage:
#   ocapps-update check                      show installed and latest version
#   ocapps-update update [--dry-run] [--force]
#   ocapps-update recover                    finish an update cut by a power loss
#   ocapps-update test-mail                  send a test email
#
# update waits until the latest release is OCAPPS_UPDATE_MIN_AGE_DAYS old
# (default 3). If a newer release comes out meanwhile, the wait starts again.
# --force skips that wait, and also replaces a development build or retries a
# version that was rolled back before.
#
# The result is sent to OCAPPS_UPDATE_MAIL_TO with the SMTP settings of
# OpenCloud. Without an address, or if it cannot be sent, the web extensions
# show it to the administrators.
#
# Exit codes: 0 ok or nothing to do, 1 error before touching the service,
# 3 update failed and rolled back, 4 the rollback failed too.

set -euo pipefail

REPO=${OCAPPS_UPDATE_REPO:-gnacho/ocapps}
BIN=${OCAPPS_UPDATE_BIN:-/usr/local/bin/ocapps}
ENV_FILE=${OCAPPS_UPDATE_ENV:-/etc/ocapps/env}
SERVICE=${OCAPPS_UPDATE_SERVICE:-opencloud-apps}
BACKUP_DIR=${OCAPPS_UPDATE_BACKUP_DIR:-/var/backups/ocapps-update}
MIN_AGE_DAYS=${OCAPPS_UPDATE_MIN_AGE_DAYS:-3}
KEEP_BACKUPS=${OCAPPS_UPDATE_KEEP:-2}
# Seconds to wait for the new version. Migrations run before it listens.
START_TIMEOUT=${OCAPPS_UPDATE_START_TIMEOUT:-180}
# Seconds it has to stay up after answering.
SETTLE=${OCAPPS_UPDATE_SETTLE:-15}

MAIL_TO=${OCAPPS_UPDATE_MAIL_TO:-}
# File with the NOTIFICATIONS_SMTP_* settings.
SMTP_FILE=${OCAPPS_UPDATE_SMTP_FILE:-/etc/opencloud/opencloud.env}

WORK=''
FROM_VERSION=''
TO_VERSION=''
BACKUP='' # set while an update is unfinished
OLD_HEALTH=''

say() { printf '%s\n' "$*"; }
warn() { printf '%s\n' "$*" >&2; }
die() { warn "error: $*"; exit 1; }

env_value() { # env_value <KEY> <default>; the file is read, never sourced
    local v
    v=$(sed -n "s|^$1=||p" "$ENV_FILE" 2>/dev/null | tail -1) || true
    v=${v%\"}; v=${v#\"}
    printf '%s\n' "${v:-$2}"
}

health_url() {
    local addr
    addr=$(env_value OCAPPS_LISTEN_ADDR 127.0.0.1:8077)
    case "$addr" in
        0.0.0.0:*) addr="127.0.0.1:${addr#0.0.0.0:}" ;;
        \[::\]:*) addr="[::1]:${addr#\[::\]:}" ;;
        :*) addr="127.0.0.1$addr" ;;
    esac
    printf 'http://%s/healthz\n' "$addr"
}

health() { curl -sf --max-time 5 "$(health_url)"; }

health_version() { python3 -c 'import json,sys; print(json.load(sys.stdin).get("version",""))'; }

# healthy <health json> <version>: that version answers, and every module that
# was ok before the update still is.
healthy() {
    python3 - "$OLD_HEALTH" "$1" "$2" 2>/dev/null <<'PY'
import json, sys
before = json.loads(sys.argv[1]).get("modules", {})
now = json.loads(sys.argv[2])
modules = now.get("modules", {})
ok = now.get("version") == sys.argv[3] and all(
    modules.get(m) == "ok" for m, s in before.items() if s == "ok")
sys.exit(0 if ok else 1)
PY
}

is_release() { [[ "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; }

newer() { # newer <a> <b>: a is a later version than b
    [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$1" ]
}

# Prints "<version> <age in whole days>" of the latest release.
latest_release() {
    curl -sSfL --proto '=https' --max-time 30 -H 'Accept: application/vnd.github+json' \
        "https://api.github.com/repos/$REPO/releases/latest" | python3 -c '
import datetime, json, sys
r = json.load(sys.stdin)
at = datetime.datetime.fromisoformat(r["published_at"].replace("Z", "+00:00"))
age = datetime.datetime.now(datetime.timezone.utc) - at
tag = r["tag_name"]
print(tag[1:] if tag.startswith("v") else tag, age.days)'
}

goarch() {
    case "$(uname -m)" in
        x86_64|amd64) echo amd64 ;;
        aarch64|arm64) echo arm64 ;;
        *) return 1 ;;
    esac
}

download() { # download <version>: leaves the verified binary in $WORK/ocapps
    local arch tarball base
    arch=$(goarch) || { warn "unsupported architecture"; return 1; }
    tarball="ocapps_$1_linux_$arch.tar.gz"
    base="https://github.com/$REPO/releases/download/v$1"
    curl -sSfL --proto '=https' --max-time 300 -o "$WORK/$tarball" "$base/$tarball" || return 1
    curl -sSfL --proto '=https' --max-time 60 -o "$WORK/checksums.txt" "$base/checksums.txt" || return 1
    ( cd "$WORK" && awk -v f="$tarball" '$2 == f' checksums.txt > wanted &&
        [ -s wanted ] && sha256sum --quiet -c wanted ) || { warn "checksum mismatch for $tarball"; return 1; }
    tar -xzf "$WORK/$tarball" -C "$WORK" ocapps
}

db_files() { # relative paths of the databases, with their -wal and -shm
    ( cd "$1" && find . -type f \( -name '*.db' -o -name '*.db-wal' -o -name '*.db-shm' \) -printf '%P\n' )
}

enough_space() {
    local need free
    need=$(cd "$1" && db_files . | tr '\n' '\0' | du -ck --apparent-size --files0-from=- | tail -1 | cut -f1)
    # Room for the copy, for a migration that rewrites the databases, and for
    # the two binaries.
    need=$((need * 2 + 102400))
    free=$(df -Pk "$BACKUP_DIR" | awk 'NR == 2 {print $4}')
    [ "$free" -ge "$need" ] || { warn "not enough space in $BACKUP_DIR: $free KB free, $need KB needed"; return 1; }
}

copy_databases() { # copy_databases <from> <to>
    local f
    while IFS= read -r f; do
        mkdir -p "$2/$(dirname "$f")" || return 1
        # By rename, so an interruption never leaves half a file.
        cp -p "$1/$f" "$2/$f.copying" && mv -f "$2/$f.copying" "$2/$f" || return 1
    done < <(db_files "$1")
    sync -f "$2"
}

wait_healthy() { # wait_healthy <version>
    local end now pid
    end=$((SECONDS + START_TIMEOUT))
    while [ "$SECONDS" -lt "$end" ]; do
        sleep 1
        now=$(health) || continue
        healthy "$now" "$1" || continue
        pid=$(systemctl show -p MainPID --value "$SERVICE")
        sleep "$SETTLE"
        # An explicit status: this also runs inside the EXIT trap, where some
        # versions of bash take a bare return as the status before the trap.
        if now=$(health) && healthy "$now" "$1" &&
            [ "$pid" = "$(systemctl show -p MainPID --value "$SERVICE")" ]; then
            return 0
        fi
        return 1
    done
    return 1
}

replace_binary() { # by rename: a running binary cannot be written in place
    cp -p "$1" "$BIN.new" && chmod 755 "$BIN.new" && mv -f "$BIN.new" "$BIN"
}

send_mail() { # send_mail <subject> <body>
    timeout 60 python3 - "$SMTP_FILE" "$MAIL_TO" "$1" "$2" <<'PY'
import email.message, email.utils, smtplib, ssl, sys

path, to, subject, body = sys.argv[1:]
conf = {}
with open(path) as f:
    for line in f:
        key, sep, value = line.strip().partition("=")
        if sep and key.startswith("NOTIFICATIONS_SMTP_"):
            if len(value) > 1 and value[0] == value[-1] and value[0] in "\"'":
                value = value[1:-1]
            conf[key[len("NOTIFICATIONS_SMTP_"):]] = value

host = conf.get("HOST")
if not host:
    sys.exit("no SMTP server in " + path)
sender = conf.get("SENDER", "")
address = email.utils.parseaddr(sender)[1]
encryption = conf.get("ENCRYPTION", "none").lower()
port = int(conf.get("PORT") or {"ssltls": 465, "starttls": 587}.get(encryption, 25))
context = ssl.create_default_context()
if conf.get("INSECURE", "").lower() in ("true", "1"):
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE

msg = email.message.EmailMessage()
msg["From"], msg["To"], msg["Subject"] = sender, to, subject
msg["Date"] = email.utils.formatdate()
msg["Message-ID"] = email.utils.make_msgid(domain=address.rpartition("@")[2] or None)
msg.set_content(body)

if encryption == "ssltls":
    server = smtplib.SMTP_SSL(host, port, timeout=20, context=context)
else:
    server = smtplib.SMTP(host, port, timeout=20)
with server:
    if encryption == "starttls":
        server.starttls(context=context)
    if conf.get("PASSWORD") and conf.get("AUTHENTICATION", "").lower() != "none":
        server.login(conf.get("USERNAME") or address, conf["PASSWORD"])
    server.send_message(msg)
PY
}

# notify <updated|rolled_back|failed>: by email, or else for the extensions.
# It never changes the result of the update.
notify() {
    local result=$1 data file tmp subject body
    data=$(env_value OCAPPS_DATA_DIR /var/lib/ocapps)
    file="$data/update-notice.json"
    case "$result" in
        updated)
            subject="ocapps updated to $TO_VERSION"
            body="ocapps was updated from $FROM_VERSION to $TO_VERSION." ;;
        rolled_back)
            subject="ocapps could not be updated to $TO_VERSION"
            body="The update from $FROM_VERSION to $TO_VERSION failed. ocapps $FROM_VERSION is running again with its data." ;;
        *)
            subject="ocapps is not running: the update to $TO_VERSION failed"
            body="The update from $FROM_VERSION to $TO_VERSION failed, and so did going back. The backup is in $BACKUP." ;;
    esac
    body="$body

Server: $(uname -n)
Details: journalctl -u ocapps-update
Changes: https://github.com/$REPO/releases/tag/v$TO_VERSION"
    if [ -n "$MAIL_TO" ]; then
        if send_mail "$subject" "$body"; then
            rm -f "$file"
            say "result sent to $MAIL_TO"
            return 0
        fi
        warn "the email could not be sent, the web extensions will show the result"
    fi
    # By rename: the directory belongs to the service user.
    tmp=$(mktemp "$data/.update-notice.XXXXXX") || return 0
    printf '{"id":"%s","result":"%s","from":"%s","to":"%s","at":"%s"}\n' \
        "$(date +%s)" "$result" "$FROM_VERSION" "$TO_VERSION" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$tmp"
    chmod 644 "$tmp"
    mv -f "$tmp" "$file" || rm -f "$tmp"
    return 0
}

restore() {
    local data f
    data=$(env_value OCAPPS_DATA_DIR /var/lib/ocapps)
    systemctl stop "$SERVICE" || return 1
    # A -wal left by the new version must not be replayed on the old database.
    while IFS= read -r f; do
        case "$f" in *-wal|*-shm) rm -f "$data/$f" || return 1 ;; esac
    done < <(db_files "$data")
    copy_databases "$BACKUP/data" "$data" || return 1
    # Last: the old binary in place means that the databases are back too.
    replace_binary "$BACKUP/ocapps" || return 1
    sync -f "$BIN"
    systemctl start "$SERVICE"
}

finish() { # EXIT trap: an unfinished update goes back, also after a signal
    local code=$?
    trap - EXIT
    trap '' INT TERM HUP
    set +e
    if [ -n "$BACKUP" ]; then
        warn "update failed, going back to the previous version"
        code=3
        if [ -e "$BACKUP/complete" ]; then
            restore || code=4
        else
            # Stopped for the backup, nothing was replaced yet.
            systemctl start "$SERVICE" || code=4
        fi
        if [ "$code" = 3 ]; then
            wait_healthy "$(printf '%s' "$OLD_HEALTH" | health_version)" || code=4
        fi
        if [ "$code" = 4 ]; then
            warn "the rollback failed, the backup is in $BACKUP"
            notify failed
        else
            rm -f "$BACKUP_DIR/pending"
            [ -e "$BACKUP/complete" ] || rm -rf "$BACKUP"
            warn "rolled back"
            notify rolled_back
        fi
    fi
    [ -z "$WORK" ] || rm -rf "$WORK"
    exit "$code"
}

take_lock() {
    install -d -m 700 "$BACKUP_DIR"
    exec 9> "$BACKUP_DIR/lock"
    flock -n 9 || die "another update is running"
}

# The update finished well: TO_VERSION stays.
accept() {
    BACKUP=''
    rm -f "$BACKUP_DIR/failed" "$BACKUP_DIR/pending"
}

# An update writes its state to "pending" and removes it at the end. If it is
# still there, a power cut or a kill stopped the script before it could go back.
cmd_recover() {
    local end now version=''
    [ "$(id -u)" = 0 ] || die "run as root"
    [ -e "$BACKUP_DIR/pending" ] || { say "no unfinished update"; return 0; }
    take_lock
    { read -r BACKUP; read -r FROM_VERSION; read -r TO_VERSION; read -r OLD_HEALTH; } < "$BACKUP_DIR/pending"
    say "the update from $FROM_VERSION to $TO_VERSION was interrupted"
    trap finish EXIT
    trap 'exit 1' INT TERM HUP
    systemctl start "$SERVICE" || true
    end=$((SECONDS + START_TIMEOUT))
    while [ "$SECONDS" -lt "$end" ]; do
        if now=$(health) && version=$(printf '%s' "$now" | health_version) && healthy "$now" "$version"; then
            break
        fi
        version=''
        sleep 1
    done
    # What works is kept, whatever version it is: it may have newer data.
    if [ -z "$version" ] || ! wait_healthy "$version"; then return 3; fi
    [ -e "$BACKUP/complete" ] || rm -rf "$BACKUP"
    say "ocapps $version works, nothing to restore"
    if [ "$version" = "$TO_VERSION" ]; then
        accept
        notify updated
    else
        BACKUP=''
        rm -f "$BACKUP_DIR/pending"
        if [ "$version" = "$FROM_VERSION" ]; then notify rolled_back; fi
    fi
}

prune_backups() {
    find "$BACKUP_DIR" -mindepth 1 -maxdepth 1 -type d -name '20*' | sort -r |
        tail -n +$((KEEP_BACKUPS + 1)) | while IFS= read -r d; do rm -rf "$d"; done
}

cmd_check() {
    local installed latest age
    installed=$(health | health_version 2>/dev/null) || die "ocapps does not answer on $(health_url)"
    read -r latest age < <(latest_release) || die "cannot read the latest release"
    say "installed: $installed"
    say "latest:    $latest (published $age days ago)"
}

cmd_update() {
    local dry=0 force=0 installed latest age data dir
    while [ $# -gt 0 ]; do
        case "$1" in
            --dry-run) dry=1 ;;
            --force) force=1 ;;
            *) die "unknown option: $1" ;;
        esac
        shift
    done
    [ "$(id -u)" = 0 ] || die "run as root"
    [[ "$MIN_AGE_DAYS" =~ ^[0-9]+$ ]] || die "OCAPPS_UPDATE_MIN_AGE_DAYS must be a number"
    [[ "$KEEP_BACKUPS" =~ ^[1-9][0-9]*$ ]] || die "OCAPPS_UPDATE_KEEP must be 1 or more"

    if [ -e "$BACKUP_DIR/pending" ]; then
        if [ "$dry" = 1 ]; then say "there is an unfinished update, it would be recovered"; return 0; fi
        cmd_recover
        return 0
    fi

    # A service that is already broken is not updated: a bad release could not
    # be told apart from the earlier problem.
    OLD_HEALTH=$(health) || die "ocapps does not answer on $(health_url), not updating"
    installed=$(printf '%s' "$OLD_HEALTH" | health_version)
    read -r latest age < <(latest_release) || die "cannot read the latest release"
    is_release "$latest" || die "unexpected version: $latest"

    if [ "$installed" = "$latest" ]; then say "up to date ($installed)"; return 0; fi
    if ! is_release "$installed"; then
        [ "$force" = 1 ] || { say "development build ($installed), kept unless --force"; return 0; }
    elif ! newer "$latest" "$installed"; then
        say "installed $installed is newer than $latest, nothing to do"
        return 0
    fi
    if [ "$force" != 1 ]; then
        if [ "$(cat "$BACKUP_DIR/failed" 2>/dev/null)" = "$latest" ]; then
            say "$latest was rolled back before, skipped unless --force"
            return 0
        fi
        if [ "$age" -lt "$MIN_AGE_DAYS" ]; then
            say "$latest is $age days old, waiting until it is $MIN_AGE_DAYS"
            return 0
        fi
    fi
    say "$installed -> $latest"
    if [ "$dry" = 1 ]; then say "dry run, nothing changed"; return 0; fi

    take_lock
    trap finish EXIT
    trap 'exit 1' INT TERM HUP
    WORK=$(mktemp -d)
    data=$(env_value OCAPPS_DATA_DIR /var/lib/ocapps)
    [ -d "$data" ] || die "data directory $data not found"
    download "$latest" || die "cannot download $latest"
    enough_space "$data" || die "not updating"

    FROM_VERSION=$installed
    TO_VERSION=$latest
    dir="$BACKUP_DIR/$(date +%Y%m%d-%H%M%S)-$installed"
    mkdir -m 700 "$dir" "$dir/data"
    printf '%s\n' "$dir" "$installed" "$latest" "$(printf '%s' "$OLD_HEALTH" | tr -d '\n')" > "$BACKUP_DIR/pending.new"
    mv -f "$BACKUP_DIR/pending.new" "$BACKUP_DIR/pending"
    sync -f "$BACKUP_DIR"
    BACKUP=$dir
    systemctl stop "$SERVICE"
    copy_databases "$data" "$dir/data"
    cp -p "$BIN" "$dir/ocapps"
    sync -f "$dir"
    touch "$dir/complete"
    # Written first and removed on success.
    printf '%s\n' "$latest" > "$BACKUP_DIR/failed"
    sync -f "$BACKUP_DIR"
    chown root:root "$WORK/ocapps"
    replace_binary "$WORK/ocapps"
    systemctl start "$SERVICE"
    wait_healthy "$latest" || { warn "$latest did not become healthy"; return 3; }

    accept
    prune_backups
    say "updated to $latest, backup in $dir"
    notify updated
}

cmd_test_mail() {
    [ -n "$MAIL_TO" ] || die "OCAPPS_UPDATE_MAIL_TO is not set"
    send_mail "ocapps test email" "The results of the automatic updates of ocapps will arrive here." ||
        die "the email could not be sent"
    say "sent to $MAIL_TO"
}

main() {
    local cmd=${1:-} c
    shift || true
    for c in curl python3 systemctl flock; do
        command -v "$c" >/dev/null 2>&1 || die "missing dependency: $c"
    done
    case "$cmd" in
        check) cmd_check ;;
        update) cmd_update "$@" ;;
        recover) cmd_recover ;;
        test-mail) cmd_test_mail ;;
        *) sed -n '2,21p' "$0" | sed 's/^# \{0,1\}//'; exit 1 ;;
    esac
}

# Sourced by the tests. Only the script itself dispatches.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    main "$@"
fi
