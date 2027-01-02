#!/usr/bin/env bash
# Tests for the binary updater. No root, no network, no systemd: the commands
# it calls are replaced by stubs in PATH, and the "service" is a pid file.
#
# A fake binary is a text file "<version> <ok|broken|crash>". Starting it
# appends its version to the database, like a migration would.
#
# Run: bash deploy/ocapps-update_test.sh

set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export T="$work"

export OCAPPS_UPDATE_BIN="$work/bin/ocapps"
export OCAPPS_UPDATE_ENV="$work/settings"
export OCAPPS_UPDATE_BACKUP_DIR="$work/backups"
export OCAPPS_UPDATE_START_TIMEOUT=3
export OCAPPS_UPDATE_SETTLE=0
export OCAPPS_UPDATE_SMTP_FILE="$work/smtp"

failures=0
expect() { # expect <description> <expected> <actual>
    if [ "$2" = "$3" ]; then printf 'ok   %s\n' "$1"
    else printf "FAIL %s (expected '%s', got '%s')\n" "$1" "$2" "$3"; failures=$((failures + 1)); fi
}

mkdir -p "$work/stubs"
stub() { cat > "$work/stubs/$1"; chmod +x "$work/stubs/$1"; }

stub id <<'S'
#!/bin/sh
echo 0
S
stub chown <<'S'
#!/bin/sh
exit 0
S
stub uname <<'S'
#!/bin/sh
echo x86_64
S
stub systemctl <<'S'
#!/usr/bin/env bash
echo "$1" >> "$T/calls"
case "$1" in
    stop)
        rm -f "$T/pid"
        if [ -e "$T/kill-stop" ]; then rm "$T/kill-stop"; kill -KILL "$PPID"; fi ;;
    start)
        [ ! -e "$T/pid" ] || exit 0
        read -r version mode < "$T/bin/ocapps"
        printf ' %s' "$version" >> "$T/data/news/ocnews.db"
        echo "wal $version" > "$T/data/news/ocnews.db-wal"
        [ "$mode" = crash ] || echo "$RANDOM" > "$T/pid"
        if [ -e "$T/kill-start" ]; then rm "$T/kill-start"; kill -KILL "$PPID"; fi
        if [ -e "$T/signal" ]; then rm "$T/signal"; kill -TERM "$PPID"; fi ;;
    show) cat "$T/pid" 2>/dev/null || echo 0 ;;
esac
S
stub curl <<'S'
#!/usr/bin/env bash
out='' url='' prev=''
for a in "$@"; do
    [ "$prev" = -o ] && out=$a
    case "$a" in http*) url=$a ;; esac
    prev=$a
done
case "$url" in
    http://127.0.0.1:8099/healthz)
        [ -e "$T/pid" ] || exit 7
        read -r version mode < "$T/bin/ocapps"
        notes=ok; [ "$mode" = broken ] && notes='failed: migration'
        printf '{"version":"%s","modules":{"news":"ok","notes":"%s","prm":"disabled"}}' "$version" "$notes" ;;
    */releases/latest) cat "$T/release.json" ;;
    */download/*) cp "$T/assets/${url##*/}" "$out" ;;
    *) exit 22 ;;
esac
S
stub cp <<'S'
#!/usr/bin/env bash
case "$*" in *data/news/ocnews.db\ *) [ ! -e "$T/full" ] || { echo "no space" >&2; exit 1; } ;; esac
exec /usr/bin/env -u _ PATH=/usr/bin:/bin cp "$@"
S
export PATH="$work/stubs:$PATH"

setup() { # setup <installed> <latest> <mode of latest> <age in days>
    rm -rf "${work:?}"/{bin,data,backups,assets,calls,full,signal,kill-stop,kill-start}
    mkdir -p "$work"/{bin,data/news,data/notes,assets}
    printf 'OCAPPS_LISTEN_ADDR=0.0.0.0:8099\nOCAPPS_DATA_DIR=%s\n' "$work/data" > "$work/settings"
    echo "$1 ok" > "$work/bin/ocapps"
    printf news > "$work/data/news/ocnews.db"
    printf notes > "$work/data/notes/notes.db"
    printf cache > "$work/data/notes/thumb.jpg"
    echo 1 > "$work/pid"
    echo "$2 $3" > "$work/assets/ocapps"
    local tarball="ocapps_$2_linux_amd64.tar.gz"
    tar -czf "$work/assets/$tarball" -C "$work/assets" ocapps
    ( cd "$work/assets" && sha256sum "$tarball" > checksums.txt )
    printf '{"tag_name":"v%s","published_at":"%s"}' "$2" \
        "$(date -u -d "$4 days ago 1 minute ago" +%Y-%m-%dT%H:%M:%SZ)" > "$work/release.json"
}
run() { code=0; out=$(bash "$here/ocapps-update.sh" "$@" 2>&1) || code=$?; }
bin() { cat "$work/bin/ocapps"; }
db() { cat "$work/data/news/ocnews.db"; }
calls() { [ ! -e "$work/calls" ] || tr '\n' ' ' < "$work/calls"; }
running() { [ -e "$work/pid" ] && echo yes || echo no; }

# --- a good release --------------------------------------------------------
setup 0.1.9 0.1.10 ok 4
run update
expect "a good release is installed" "0 0.1.10 ok" "$code $(bin)"
expect "the new version keeps its data" "news 0.1.10" "$(db)"
b=$(echo "$work"/backups/20*)
expect "the backup has the old binary" "0.1.9 ok" "$(cat "$b/ocapps")"
expect "the backup has the old databases" "news notes" "$(cat "$b/data/news/ocnews.db") $(cat "$b/data/notes/notes.db")"
expect "the backup leaves other files out" "no" "$([ -e "$b/data/notes/thumb.jpg" ] && echo yes || echo no)"
run update
expect "a second run does nothing" "0 up to date (0.1.10)" "$code $out"

# --- bad releases ----------------------------------------------------------
for mode in crash broken; do
    setup 0.1.9 0.1.10 "$mode" 4
    run update
    expect "$mode: rolled back" "3 0.1.9 ok" "$code $(bin)"
    expect "$mode: the databases are the old ones" "news 0.1.9" "$(db)"
    expect "$mode: the old version runs again" "yes" "$(running)"
    : > "$work/calls"
    run update
    expect "$mode: not tried again" "0 " "$code $(calls)"
done

# the old version must not find the -wal of the new one
setup 0.1.9 0.1.10 crash 4
run update
expect "the -wal of the new version is gone" "wal 0.1.9" "$(cat "$work/data/news/ocnews.db-wal")"

# --- interruptions ---------------------------------------------------------
setup 0.1.9 0.1.10 ok 4
touch "$work/signal"
run update
expect "a signal in the middle goes back" "3 0.1.9 ok yes" "$code $(bin) $(running)"

setup 0.1.9 0.1.10 ok 4
touch "$work/full"
run update
expect "a failed backup changes nothing" "3 0.1.9 ok yes" "$code $(bin) $(running)"
expect "an incomplete backup is removed" "0" "$(find "$work/backups" -maxdepth 1 -name '20*' | wc -l)"

# --- power cuts: the script dies without going back ------------------------
pending() { [ -e "$work/backups/pending" ] && echo pending || echo clean; }

setup 0.1.9 0.1.10 crash 4
touch "$work/kill-start"
run update
expect "cut with a bad version: it stays down" "137 0.1.10 crash no pending" "$code $(bin) $(running) $(pending)"
run recover
expect "recover goes back" "3 0.1.9 ok yes clean" "$code $(bin) $(running) $(pending)"
expect "recover restores the databases" "news 0.1.9" "$(db)"

setup 0.1.9 0.1.10 crash 4
touch "$work/kill-start"
run update
run update
expect "the daily run recovers too" "3 0.1.9 ok yes clean" "$code $(bin) $(running) $(pending)"

setup 0.1.9 0.1.10 ok 4
touch "$work/kill-start"
run update
run recover
expect "cut with a good version: it is kept" "0 0.1.10 ok yes clean" "$code $(bin) $(running) $(pending)"
expect "and its data too" "news 0.1.10" "$(db)"

setup 0.1.9 0.1.10 ok 4
touch "$work/kill-stop"
run update
expect "cut before the backup" "137 0.1.9 ok no pending" "$code $(bin) $(running) $(pending)"
run recover
expect "recover starts the old version" "0 0.1.9 ok yes clean 0" \
    "$code $(bin) $(running) $(pending) $(find "$work/backups" -maxdepth 1 -name '20*' | wc -l)"

# cut in the middle of going back, and then started by hand
setup 0.1.9 0.1.10 crash 4
touch "$work/kill-start"
run update
echo "0.1.9 ok" > "$work/bin/ocapps"
echo by-hand > "$work/data/news/ocnews.db"
run recover
expect "a version that works is not restored over" "0 by-hand clean" "$code $(head -1 "$work/data/news/ocnews.db") $(pending)"

run recover
expect "without an unfinished update it does nothing" "0 no unfinished update" "$code $out"

# --- cases that must not touch the service ---------------------------------
setup 0.1.9 0.1.10 ok 4
echo tampered >> "$work/assets/ocapps_0.1.10_linux_amd64.tar.gz"
run update
expect "a bad checksum is refused" "1 0.1.9 ok " "$code $(bin) $(calls)"

setup 0.1.9 0.1.10 ok 2
run update
expect "a recent release waits" "0 0.1.9 ok " "$code $(bin) $(calls)"
run update --force
expect "--force does not wait" "0 0.1.10 ok" "$code $(bin)"

setup dev 0.1.10 ok 4
run update
expect "a development build is kept" "0 dev ok " "$code $(bin) $(calls)"

setup 0.1.11 0.1.10 ok 4
run update --force
expect "it never goes to an older version" "0 0.1.11 ok " "$code $(bin) $(calls)"

setup 0.1.9 0.1.10 ok 4
rm "$work/pid"
run update
expect "a service that is down is left alone" "1 0.1.9 ok " "$code $(bin) $(calls)"

setup 0.1.9 0.1.10 ok 4
run update --dry-run
expect "--dry-run changes nothing" "0 0.1.9 ok " "$code $(bin) $(calls)"

# --- old backups -----------------------------------------------------------
setup 0.1.9 0.1.10 ok 4
mkdir -p "$work"/backups/{20260101-000000-0.1.1,20260102-000000-0.1.2,20260103-000000-0.1.3}
run update
expect "only the last two backups are kept" "2 no" \
    "$(find "$work/backups" -maxdepth 1 -name '20*' | wc -l) $([ -e "$work/backups/20260102-000000-0.1.2" ] && echo yes || echo no)"

# --- telling the result ----------------------------------------------------
notice() { sed -n 's/.*"result":"\([a-z_]*\)","from":"\([^"]*\)","to":"\([^"]*\)".*/\1 \2 \3/p' "$work/data/update-notice.json" 2>/dev/null || true; }
cat > "$work/smtpd.py" <<'S'
import socket, sys
s = socket.create_server(("127.0.0.1", 0)); open(sys.argv[1] + ".port", "w").write(str(s.getsockname()[1]))
while True:
    c, _ = s.accept(); f = c.makefile("rwb", 0); f.write(b"220 x\r\n"); data = False
    for line in f:
        if data:
            open(sys.argv[1], "ab").write(line); data = line != b".\r\n"
            if not data: f.write(b"250 ok\r\n")
        elif line.upper().startswith(b"DATA"): data = True; f.write(b"354 go\r\n")
        elif line.upper().startswith(b"QUIT"): f.write(b"221 bye\r\n"); break
        else: f.write(b"250 ok\r\n")
    c.close()
S
python3 "$work/smtpd.py" "$work/mail" & smtpd=$!
trap 'kill "$smtpd" 2>/dev/null; rm -rf "$work"' EXIT
for _ in $(seq 50); do [ -s "$work/mail.port" ] && break; sleep 0.1; done
smtp() { # smtp <port>
    printf 'NOTIFICATIONS_SMTP_HOST=127.0.0.1\nNOTIFICATIONS_SMTP_PORT="%s"\nNOTIFICATIONS_SMTP_SENDER=Cloud <cloud@example.com>\nNOTIFICATIONS_SMTP_ENCRYPTION=none\n' "$1" > "$work/smtp"
}

setup 0.1.9 0.1.10 ok 4; run update
expect "without an address the extensions tell it" "0 updated 0.1.9 0.1.10" "$code $(notice)"
setup 0.1.9 0.1.10 crash 4; run update
expect "a rollback is told too" "3 rolled_back 0.1.9 0.1.10" "$code $(notice)"

export OCAPPS_UPDATE_MAIL_TO=admin@example.com
smtp "$(cat "$work/mail.port")"
setup 0.1.9 0.1.10 ok 4; echo old > "$work/data/update-notice.json"; run update
expect "a good update is sent by email" "0 1 no" \
    "$code $(grep -c '^Subject: ocapps updated to 0.1.10' "$work/mail") $([ -e "$work/data/update-notice.json" ] && echo yes || echo no)"
: > "$work/mail"; setup 0.1.9 0.1.10 crash 4; run update
expect "a rollback is sent by email" "3 1" "$code $(grep -c '^Subject: ocapps could not be updated' "$work/mail")"
smtp 1
setup 0.1.9 0.1.10 ok 4; run update
expect "if the email fails the extensions tell it" "0 updated 0.1.9 0.1.10" "$code $(notice)"
rm "$work/smtp"
setup 0.1.9 0.1.10 crash 4; run update
expect "no SMTP settings: same, after a rollback" "3 rolled_back 0.1.9 0.1.10" "$code $(notice)"

if [ "$failures" != 0 ]; then printf '%s failed\n' "$failures"; exit 1; fi
echo "all passed"
