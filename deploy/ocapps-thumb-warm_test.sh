#!/usr/bin/env bash
# Tests for the thumbnail warm-up. No root, no network, no systemd: the script
# is sourced and only its parsing is exercised, which is where both bugs it has
# had so far lived (a hardcoded port and a mis-split user list).
#
# Run: bash deploy/ocapps-thumb-warm_test.sh

set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# shellcheck source=ocapps-thumb-warm.sh
source "$here/ocapps-thumb-warm.sh"

failures=0
ok() { printf 'ok   %s\n' "$1"; }
bad() { printf 'FAIL %s\n' "$1"; failures=$((failures + 1)); }

expect() { # expect <description> <expected> <actual>
    if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (expected '$2', got '$3')"; fi
}

write_env() { # write_env <line>...
    ENV_FILE="$work/env"
    : >"$ENV_FILE"
    for line in "$@"; do printf '%s\n' "$line" >>"$ENV_FILE"; done
}

# --- the port comes from the service configuration ---------------------------
# The regression that motivated shipping this file: the default moved from 8096
# to 8077 and the copy on the server kept the old one.

OCAPPS_API_BASE=""
write_env 'OCAPPS_LISTEN_ADDR=0.0.0.0:8077'
expect "port read from OCAPPS_LISTEN_ADDR" "http://127.0.0.1:8077" "$(api_base)"

write_env 'OCAPPS_LISTEN_ADDR=127.0.0.1:9999'
expect "a non-default port is honoured" "http://127.0.0.1:9999" "$(api_base)"

write_env 'OCAPPS_LOG_LEVEL=info'
expect "no listen address falls back to the current default" \
    "http://127.0.0.1:8077" "$(api_base)"

write_env 'OCAPPS_LISTEN_ADDR=:not-a-port'
expect "a malformed address falls back instead of building a broken URL" \
    "http://127.0.0.1:8077" "$(api_base)"

OCAPPS_API_BASE="http://example.test:1234"
expect "an explicit API base wins" "http://example.test:1234" "$(api_base)"
OCAPPS_API_BASE=""

# --- the user list ------------------------------------------------------------

write_env 'OCAPPS_PHOTOS_USERS=alice:tok1'
expect "a single user" "alice	tok1" "$(photo_users)"

# The bug this replaces: splitting the whole line on ":" gave alice a token of
# "tok1,bob:tok2", so every request 401s and bob is never warmed at all.
write_env 'OCAPPS_PHOTOS_USERS=alice:tok1,bob:tok2'
expect "two users, each with its own token" \
    "alice	tok1
bob	tok2" "$(photo_users)"

# App tokens are opaque and OpenCloud's contain punctuation, so only the first
# colon separates.
write_env 'OCAPPS_PHOTOS_USERS=alice:aaa:bbb-ccc'
expect "a token containing colons stays intact" "alice	aaa:bbb-ccc" "$(photo_users)"

write_env 'OCAPPS_PHOTOS_USERS=alice:tok1,,bob:tok2'
expect "an empty entry is skipped rather than warming an empty user" \
    "alice	tok1
bob	tok2" "$(photo_users)"

write_env 'OCAPPS_PHOTOS_USERS=alice:tok1,bob-with-no-token'
expect "an entry with no token is skipped, not warmed with an empty one" \
    "alice	tok1" "$(photo_users)"

write_env 'OCAPPS_PHOTOS_USER=admin' 'OCAPPS_PHOTOS_APP_TOKEN=legacy-tok'
expect "the legacy single-user pair is folded in" "admin	legacy-tok" "$(photo_users)"

write_env 'OCAPPS_PHOTOS_USERS=alice:tok1' 'OCAPPS_PHOTOS_USER=admin' \
    'OCAPPS_PHOTOS_APP_TOKEN=legacy-tok'
expect "the list wins over the legacy pair" "alice	tok1" "$(photo_users)"

write_env 'OCAPPS_LOG_LEVEL=info'
expect "no photos user at all yields nothing" "" "$(photo_users)"

# --- the environment file is read, never sourced -------------------------------
# Measured on the instance: `. /etc/ocapps/env` dies with "flatness: not found",
# because a value contains spaces. Sourcing it would break the warm-up on a
# perfectly valid file.

write_env 'OCAPPS_NEWS_USER_AGENT=ocapps news flatness reader' \
    'OCAPPS_PHOTOS_USERS=alice:tok1'
expect "a value with spaces does not break the parse" "alice	tok1" "$(photo_users)"
expect "and the value itself is read whole" \
    "ocapps news flatness reader" "$(env_value OCAPPS_NEWS_USER_AGENT "$ENV_FILE")"

write_env 'OCAPPS_PHOTOS_USERS_EXTRA=bob:tok2' 'OCAPPS_PHOTOS_USERS=alice:tok1'
expect "a key is matched from the start of the line, not anywhere in it" \
    "alice	tok1" "$(photo_users)"

# --- the credential never reaches the process list -----------------------------
# One request per photo with `curl -u` means the token is visible in `ps` for
# the length of the whole run.

credentials_file alice "sup3r:secret"; creds=$CREDS_FILE
expect "the credential file is only readable by its owner" \
    "600" "$(stat -c '%a' "$creds")"
expect "and holds the pair curl expects" \
    'user = "alice:sup3r:secret"' "$(cat "$creds")"
rm -f "$creds"

# An OpenCloud app token is words separated by spaces. That is why the
# environment file cannot be sourced, and it is what the quoting in the config
# file is for: unquoted, curl would read the credential as the first word only.
credentials_file "nacho@example.com" "flatness tracing perch domestic"; creds=$CREDS_FILE
expect "a token containing spaces is quoted for curl" \
    'user = "nacho@example.com:flatness tracing perch domestic"' "$(cat "$creds")"
rm -f "$creds"

# A token is opaque, so the one shape that would corrupt the config file is
# worth knowing about rather than discovering as a 401 on a long run.
credentials_file alice 'has"a"quote'; creds=$CREDS_FILE
case "$(cat "$creds")" in
    *'has"a"quote'*) ok "a token is written verbatim, quotes included" ;;
    *) bad "the token was mangled on the way to the config file" ;;
esac
rm -f "$creds"

# --- the credential does not outlive the run ------------------------------------
# The first version cleaned up with a RETURN trap inside warm_user, which does
# not run when the process is signalled - and `systemctl stop` on a oneshot
# service signals it. Measured on the instance: six 0600 files holding a working
# app token, one per interrupted run, left in /tmp until a reboot.

CREDS_FILES=""
credentials_file alice tok1; a=$CREDS_FILE
credentials_file bob tok2; b=$CREDS_FILE
expect "every credential file is registered for cleanup" \
    "2" "$(printf '%s' "$CREDS_FILES" | wc -w)"
cleanup
if [ -e "$a" ] || [ -e "$b" ]; then
    bad "cleanup left a credential file behind"
else
    ok "cleanup removes every credential file, not just the last one"
fi
expect "and empties the list, so a second cleanup is harmless" "" "$CREDS_FILES"
cleanup
ok "cleanup is idempotent, which is what lets it be both a trap and an explicit call"

credentials_file carol tok3; c=$CREDS_FILE
rm -f "$c"
cleanup
ok "cleanup survives a file that is already gone (warm_user removes its own)"

# The trap is the part that actually matters, so assert it is installed rather
# than trusting that the line is still there.
case "$(trap -p EXIT)" in
    *cleanup*) ok "cleanup is trapped on EXIT" ;;
    *) bad "nothing is trapped on EXIT: a normal end would leak a token" ;;
esac
for sig in INT TERM HUP; do
    case "$(trap -p $sig)" in
        *on_signal*) ok "the signal handler is installed for $sig" ;;
        *) bad "nothing is trapped on $sig: an interrupted run would leak a token" ;;
    esac
done

# A handler that cleans up without exiting is not enough, and that is not a
# theoretical worry: measured on the instance, the script kept running for at
# least 20s after SIGINT, which means systemctl stop waits out TimeoutStopSec
# and then SIGKILLs - and SIGKILL runs no trap, so the credential survives.
( trap -p INT; trap -p TERM ) | grep -q on_signal || bad "signals are not routed through on_signal"
if declare -f on_signal | grep -q 'kill -"\?\$sig'; then
    ok "the handler re-sends the signal, so the process really dies of it"
else
    bad "the handler does not re-send the signal: a stop would hang until SIGKILL"
fi

# --- the asset listing ---------------------------------------------------------

expect "ids and dates are extracted in order" \
    "7 1700000000
8 0" \
    "$(asset_page '{"assets":[{"id":7,"takenAt":1700000000},{"id":8,"takenAt":null}]}')"

expect "an empty page yields nothing, which is what ends the walk" \
    "" "$(asset_page '{"assets":[]}')"

expect "a listing with no assets key is not a crash" \
    "" "$(asset_page '{}')"

if asset_page 'not json at all' >/dev/null 2>&1; then
    bad "a non-JSON listing should fail loudly"
else
    ok "a non-JSON listing fails loudly instead of warming nothing in silence"
fi

# --- main() refuses to run blind -----------------------------------------------

ENV_FILE="$work/does-not-exist"
if (main) >/dev/null 2>&1; then
    bad "a missing environment file should be an error"
else
    ok "a missing environment file is an error, not a silent no-op"
fi

write_env 'OCAPPS_LOG_LEVEL=info'
if out=$( (main) 2>&1 ); then
    case "$out" in
        *"no photos user configured"*) ok "no configured user is a clean exit" ;;
        *) bad "no configured user exited 0 but said: $out" ;;
    esac
else
    bad "no configured user should exit 0: photos is multi-tenant and may have none"
fi

printf '\n%s\n' "failures: $failures"
[ "$failures" -eq 0 ]
