#!/usr/bin/env bash
# ocapps-thumb-warm.sh - pre-generate the photos thumbnail cache.
#
# Walks each configured user's asset index and asks the API for every
# thumbnail. Ones already cached answer in milliseconds; missing ones are
# generated now, slowly and at idle priority, so the app does not have to
# generate them while somebody is scrolling. Safe to re-run: it is idempotent
# by construction, since a warm cache entry is just a cheap request.
#
# Usage: ocapps-thumb-warm.sh [--width 400] [--limit 200] [--pause 0.2]
# Stop:  systemctl stop ocapps-thumb-warm
#
# Requires: curl, python3 (both already required elsewhere in deploy/).
#
# Overrides, used by the tests, so none of this needs root or a server:
#   OCAPPS_ENV_FILE  path of the service environment file
#   OCAPPS_API_BASE  API base URL, skips deriving it from the environment file
set -euo pipefail

ENV_FILE="${OCAPPS_ENV_FILE:-/etc/ocapps/env}"
API_PREFIX="/ocphotos-api"
DEFAULT_PORT=8077

WIDTH=400
PAGE=200
PAUSE=0.2

# env_value <key> <file>: read one variable out of a systemd environment file.
#
# Read rather than sourced on purpose: /etc/ocapps/env is an EnvironmentFile,
# not a shell script, and sourcing one dies on the first unquoted value that
# looks like a command. Measured on the instance: `. /etc/ocapps/env` fails
# with "flatness: not found", because a value contains spaces.
env_value() {
    local key=$1 file=$2
    grep -m1 -E "^${key}=" "$file" 2>/dev/null | cut -d= -f2- || true
}

# api_base: where the backend listens, derived from its own configuration.
#
# Not hardcoded, because hardcoding it is exactly what broke: the default port
# moved from 8096 (it collided with Jellyfin) to 8077, the copy of this script
# living on the server kept pointing at the old one, and the warm-up failed
# with "connection refused" for weeks without anyone noticing. Shipping it in
# the repository, next to the unit that runs it, is the other half of that fix.
api_base() {
    if [ -n "${OCAPPS_API_BASE:-}" ]; then
        printf '%s' "$OCAPPS_API_BASE"
        return
    fi
    local addr port
    addr=$(env_value OCAPPS_LISTEN_ADDR "$ENV_FILE")
    port=${addr##*:}
    case "$port" in '' | *[!0-9]*) port=$DEFAULT_PORT ;; esac
    printf 'http://127.0.0.1:%s' "$port"
}

# photo_users: one "user<TAB>token" line per configured user.
#
# OCAPPS_PHOTOS_USERS is a comma separated list of user:token pairs. The
# version of this script that lived on the server split the whole line on ":"
# and so, with two users configured, it took the first name and a token of
# "tok1,bob:tok2": every request 401s and the second user is never warmed at
# all. It only worked because that instance happens to have one user.
#
# The legacy single-user pair is folded in the way the Go side folds it, so a
# deployment that predates multi-tenant photos still warms up.
photo_users() {
    local list user token
    list=$(env_value OCAPPS_PHOTOS_USERS "$ENV_FILE")
    if [ -n "$list" ]; then
        # printf with a trailing newline, not without: `read` returns false on a
        # last line that has none, so its body never runs and the final entry is
        # dropped. With one configured user that is every user there is.
        printf '%s\n' "$list" | tr ',' '\n' | while IFS= read -r pair; do
            [ -n "$pair" ] || continue
            user=${pair%%:*}
            token=${pair#*:}
            [ -n "$user" ] && [ -n "$token" ] && [ "$user" != "$pair" ] || continue
            printf '%s\t%s\n' "$user" "$token"
        done
        return
    fi
    user=$(env_value OCAPPS_PHOTOS_USER "$ENV_FILE")
    token=$(env_value OCAPPS_PHOTOS_APP_TOKEN "$ENV_FILE")
    [ -n "$user" ] && [ -n "$token" ] && printf '%s\t%s\n' "$user" "$token"
}

# CREDS_FILES: every credential file this run has created, so the trap below can
# remove them however the script ends. CREDS_FILE is the last one created.
#
# A global, and the reason is not style: the obvious shape, `creds=$(make_file)`,
# puts the function in a command substitution, which is a subshell, so anything
# it records is discarded when that subshell exits. The first attempt at this
# fix did exactly that and the trap had nothing to remove - caught by the test
# asserting the list has two entries and getting zero.
CREDS_FILES=""
CREDS_FILE=""

# cleanup removes the credential files. Installed as a script-level trap and not
# as a RETURN trap inside the function that creates them, which is what the
# first version did: a RETURN trap does not run when the process is signalled,
# and `systemctl stop` on a Type=oneshot service signals it. Measured: six
# 0600 files holding a working app token, one per interrupted run, left in /tmp
# until the next reboot.
cleanup() {
    local file
    for file in $CREDS_FILES; do
        [ -n "$file" ] && rm -f "$file"
    done
    CREDS_FILES=""
}
# on_signal: clean up and then actually die from the signal.
#
# A trap that only cleans up is not enough, and this was measured: with one,
# the script kept running for at least 20 seconds after SIGINT, because a trap
# handler that does not exit simply returns to where it was. `systemctl stop`
# would then wait out TimeoutStopSec and finish the job with SIGKILL, which
# runs no trap at all - so the credential file survives anyway and the stop
# takes a minute and a half.
#
# Resetting the handler and re-sending the signal, rather than `exit 143`, is
# what makes the process die *of* the signal: systemd then reports
# Result=signal with SIGTERM, which is what SuccessExitStatus=SIGTERM in the
# unit accepts, and the exit status is honest about how it ended.
on_signal() {
    local sig=$1
    cleanup
    trap - "$sig"
    kill -"$sig" $$
}
# SIGINT is trapped for a human pressing Ctrl-C. Note that it cannot work when
# the script is started with `&` from a non-interactive shell: such a child
# inherits SIGINT and SIGQUIT *ignored*, and a signal inherited as ignored
# cannot be trapped. Measured while testing this, which is why the test does
# not claim otherwise:
#
#   SigIgn: 0000000000001006   # SIGINT(2), SIGQUIT(3), SIGPIPE(13)
#   SigCgt: 0000000000010000   # only SIGCHLD - the INT trap never installed
#
# It does not affect the unit: systemd execs it directly and stops it with
# SIGTERM, which is trapped and verified on the instance.
trap cleanup EXIT
trap 'on_signal INT' INT
trap 'on_signal TERM' TERM
trap 'on_signal HUP' HUP

# credentials_file <user> <token>: write a curl config file holding the
# credential and leave its path in CREDS_FILE. It does not print the path, so
# that callers cannot reintroduce the subshell described above.
#
# The token goes in a 0600 file instead of `curl -u`, because an argument is
# visible in `ps` to every user on the box for as long as the request lasts,
# and this script makes one request per photo. Measured on the instance, where
# the previous version leaked it on every single request:
#
#   curl -s -o /dev/null --max-time 120 -u nacho@domatix.com:<the actual token>
#
# The quoted form matters: an OpenCloud app token is words separated by spaces,
# which is also why the environment file cannot be sourced. Verified that curl
# accepts it from a config file.
credentials_file() {
    local user=$1 token=$2 file
    # umask is belt and braces - mktemp creates 0600 whatever the umask is -
    # and it is kept so that a future change of temp file mechanism does not
    # silently widen it.
    file=$(umask 077 && mktemp "${TMPDIR:-/tmp}/ocapps-warm.XXXXXX")
    printf 'user = "%s:%s"\n' "$user" "$token" >"$file"
    CREDS_FILES="$CREDS_FILES $file"
    CREDS_FILE="$file"
}

# asset_page <body>: "id takenAt" per asset, in the order the API returned them.
asset_page() {
    printf '%s' "$1" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except ValueError:
    sys.exit("thumb-warm: the asset listing is not JSON")
for a in d.get("assets") or []:
    print(a["id"], a.get("takenAt") or 0)
'
}

# warm_user <user> <token>: walk one user's index and request every thumbnail.
warm_user() {
    local user=$1 token=$2 api creds total=0 before_taken=0 before_id=0
    api=$(api_base)
    credentials_file "$user" "$token"
    creds=$CREDS_FILE

    printf 'warming up thumbnails for %s (w=%s, page %s)\n' "$user" "$WIDTH" "$PAGE"
    while :; do
        local url body ids n last
        if [ "$before_taken" = 0 ]; then
            url="$api$API_PREFIX/api/assets?limit=$PAGE"
        else
            url="$api$API_PREFIX/api/assets?limit=$PAGE&before_taken=$before_taken&before_id=$before_id"
        fi

        # Retried, because a backend restart in the middle of a six hour warm-up
        # should cost a pause and not the whole run.
        body=""
        for attempt in 1 2 3 4 5; do
            if body=$(curl -sSf -K "$creds" --max-time 60 "$url"); then break; fi
            body=""
            printf '  listing failed (attempt %s), retrying in 15s\n' "$attempt" >&2
            sleep 15
        done
        [ -n "$body" ] || { printf 'error: listing failed for %s after 5 attempts\n' "$user" >&2; return 1; }

        ids=$(asset_page "$body")
        [ -n "$ids" ] || break

        # Two at a time: the point is to be finished before the user notices,
        # not to saturate a box that is also serving the app.
        printf '%s\n' "$ids" | CREDS="$creds" API="$api" WIDTH="$WIDTH" \
            xargs -n2 -P2 sh -c \
            'curl -s -o /dev/null -K "$CREDS" --max-time 120 "$API/ocphotos-api/api/assets/$1/thumb?w=$WIDTH"' sh || true

        n=$(printf '%s\n' "$ids" | wc -l)
        total=$((total + n))
        last=$(printf '%s\n' "$ids" | tail -1)
        before_id=${last%% *}
        before_taken=${last##* }
        if [ "$before_taken" = 0 ] || [ -z "$before_taken" ]; then
            # Paging is keyed on taken_at, so a page without dates cannot be
            # continued from. Assets with no date are reached once EXIF has run.
            printf 'warning: page without dates, stopping %s at %s\n' "$user" "$total" >&2
            break
        fi
        printf '  %s thumbnails\n' "$total"
        sleep "$PAUSE"
    done
    # Removed as soon as this user is done rather than waiting for the trap: on
    # a multi-user instance there is no reason for the first user's credential
    # to stay on disk while the second one is being warmed. The path stays in
    # CREDS_FILES, because rm -f on a file that is already gone is a no-op and
    # editing the list would be a lot of fragile string surgery to save that.
    rm -f "$creds"
    printf 'done: %s assets walked for %s\n' "$total" "$user"
}

main() {
    while [ $# -gt 0 ]; do
        case "$1" in
            --width) WIDTH=$2; shift 2 ;;
            --limit) PAGE=$2; shift 2 ;;
            --pause) PAUSE=$2; shift 2 ;;
            *) printf 'usage: %s [--width N] [--limit N] [--pause S]\n' "$0" >&2; exit 1 ;;
        esac
    done

    [ -r "$ENV_FILE" ] || { printf 'error: cannot read %s\n' "$ENV_FILE" >&2; exit 1; }
    command -v python3 >/dev/null || { printf 'error: python3 is required\n' >&2; exit 1; }

    local users
    users=$(photo_users)
    # An empty list is not a failure: photos is multi-tenant and a deployment
    # with no background-scan user is a valid one, it just has nothing to warm.
    if [ -z "$users" ]; then
        printf 'nothing to do: no photos user configured in %s\n' "$ENV_FILE"
        return 0
    fi

    local failed=0
    while IFS=$'\t' read -r user token; do
        [ -n "$user" ] || continue
        # One user failing must not take the others down with it.
        warm_user "$user" "$token" || { failed=1; printf 'error: warming %s failed\n' "$user" >&2; }
    done <<<"$users"
    return "$failed"
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    main "$@"
fi
