#!/usr/bin/env bash
# Tests for the proxy probe of install.sh (#176). No root, no network, no
# systemd: only the pure classifier and the path table are exercised, which is
# where a wrong verdict would do the damage.
#
# install.sh is served to `sh` through a pipe and cannot source a second file,
# so it cannot be sourced whole either: running it would try to install. The
# block between the BEGIN/END markers is extracted and evaluated instead. If
# somebody moves or renames those markers, this test fails loudly, which is
# exactly what should happen.
#
# Run: bash deploy/install_proxy_probe_test.sh

set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
installer="$here/../install.sh"

failures=0
ok() { printf 'ok   %s\n' "$1"; }
bad() { printf 'FAIL %s\n' "$1"; failures=$((failures + 1)); }
expect() { # expect <description> <expected> <actual>
    if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (expected '$2', got '$3')"; fi
}

block=$(awk '/^# BEGIN proxy-probe/{f=1;next} /^# END proxy-probe/{f=0} f' "$installer")
if [ -z "$block" ]; then
    echo "FAIL the BEGIN/END proxy-probe markers are gone from install.sh" >&2
    exit 1
fi
eval "$block"

for fn in classify_probe probe_paths probe_one; do
    if ! declare -F "$fn" >/dev/null; then
        echo "FAIL $fn is not defined by the extracted block" >&2
        exit 1
    fi
done

# --- the verdict that started all this ---------------------------------------
# ocphotos#163: no route for the namespace, so the request falls through to the
# OpenCloud web UI, which answers its index.html with 200. The browser then
# reports: Unexpected token '<', "<!DOCTYPE "... is not valid JSON
expect "200 with HTML is a missing route" \
    "missing" "$(classify_probe 200 'text/html; charset=utf-8')"
expect "HTML is a missing route whatever the status" \
    "missing" "$(classify_probe 404 'text/html')"
expect "the content type is matched case-insensitively" \
    "missing" "$(classify_probe 200 'TEXT/HTML; charset=UTF-8')"

# --- a published route -------------------------------------------------------
# 401 with a JSON body is the healthy answer: the request reached ocapps and
# was refused for having no session.
expect "401 with JSON is a published route" \
    "published" "$(classify_probe 401 'application/json')"
expect "any JSON proves the request got past the web UI" \
    "published" "$(classify_probe 200 'application/json; charset=utf-8')"

# --- the container case ------------------------------------------------------
# The route exists and the proxy cannot reach the upstream. kytv76 had ocapps
# on 127.0.0.1:8077 with nginx in its own container, where that address is the
# container's own loopback.
for code in 502 503 504; do
    expect "$code is a published route with an unreachable upstream" \
        "unreachable" "$(classify_probe "$code" 'text/html')"
done

# --- the honest failure mode -------------------------------------------------
# Nothing answered. This must NOT be reported as a missing route: the public
# hostname frequently does not resolve from the server itself (split-horizon
# DNS), and a confident wrong answer is worse than the vague line this
# replaced.
expect "no answer at all is offline, not missing" \
    "offline" "$(classify_probe 000 '')"
expect "an empty status is offline, not missing" \
    "offline" "$(classify_probe '' '')"

# --- anything else stays inconclusive ----------------------------------------
expect "an unknown content type is inconclusive" \
    "unknown" "$(classify_probe 200 'text/plain')"
expect "no content type is inconclusive" \
    "unknown" "$(classify_probe 418 '')"

# --- the path table ----------------------------------------------------------
# Every probed path must answer without a session, so the probe never carries
# credentials, and must sit under a namespace the proxy is asked to publish.
paths=$(probe_paths)
expect "one line per namespace" "4" "$(printf '%s\n' "$paths" | wc -l | tr -d ' ')"
for want in \
    'photos /ocphotos-api/api/stats' \
    'news /index.php/apps/news/api/v1-3/folders' \
    'notes /index.php/apps/notes/api/v1/notes' \
    'admin /ocapps-admin/api/extensions'
do
    if printf '%s\n' "$paths" | grep -qxF "$want"; then
        ok "probes ${want%% *}"
    else
        bad "probes ${want%% *} (missing '$want')"
    fi
done

# /healthz and /readyz live at the root, not under a public prefix, so they are
# not reachable through the proxy and must never be used as a probe.
if printf '%s\n' "$paths" | grep -qE '(healthz|readyz)'; then
    bad "a root health route is being probed through the public URL"
else
    ok "no root health route is probed through the public URL"
fi

# --- dry-run makes no requests -----------------------------------------------
# The probe is a network request, and --dry-run must touch nothing.
out=$(sh "$installer" --dry-run --url https://cloud.example.invalid 2>&1 || true)
if printf '%s\n' "$out" | grep -q "\[dry-run\] curl .*ocphotos-api/api/stats"; then
    ok "dry-run prints the probe it would make"
else
    bad "dry-run does not print the probe it would make"
fi

# The usage text says --url is not required with --dry-run (#179): the run must
# work without it and print an obvious placeholder instead of a real target.
out=$(sh "$installer" --dry-run 2>&1 || true)
if printf '%s\n' "$out" | grep -q "\[dry-run\] curl .*cloud.example.com/ocphotos-api/api/stats"; then
    ok "dry-run works without --url and prints a placeholder target"
else
    bad "dry-run without --url did not print the probe with the placeholder"
fi

# Resolving the latest release asked api.github.com even in a dry run (#182),
# which made this test fail whenever the shared runner hit the rate limit. A
# curl that logs its calls and fails proves the dry run never reaches it.
stub=$(mktemp -d)
cat > "$stub/curl" <<'STUB'
#!/bin/sh
printf '%s\n' "$*" >> "$CURL_LOG"
exit 1
STUB
chmod +x "$stub/curl"
: > "$stub/log"
out=$(CURL_LOG="$stub/log" PATH="$stub:$PATH" sh "$installer" --dry-run 2>&1 || true)
if [ -s "$stub/log" ]; then
    bad "dry-run called curl: $(cat "$stub/log")"
else
    ok "dry-run never calls curl"
fi
rm -rf "$stub"
if printf '%s\n' "$out" | grep -q "version: latest (resolved on a real run)"; then
    ok "dry-run does not resolve the latest release over the network"
else
    bad "dry-run did not use the unresolved version placeholder"
fi
if printf '%s\n' "$out" | grep -q "Proxy still missing"; then
    bad "the unconditional 'Proxy still missing' line is still being printed"
else
    ok "the unconditional 'Proxy still missing' line is gone"
fi

# --- the report itself, end to end -------------------------------------------
# The classifier above is pure, but what the operator reads comes out of
# report_proxy: the grouping, the wording and which advice goes with which
# verdict. A fake OpenCloud on loopback exercises all five outcomes. Skipped
# rather than failed when python3 is absent, so the pure tests still run.
if command -v python3 >/dev/null 2>&1; then
    fake="$here/testdata/fake_opencloud.py"
    report=$(awk '/^report_proxy\(\) \{/{f=1} f{print} /^\}/{if(f)exit}' "$installer")
    [ -n "$report" ] || { echo "FAIL report_proxy could not be extracted" >&2; exit 1; }
    say() { printf '%s\n' "$*"; }
    eval "$report"
    check_addr="127.0.0.1:8077"

    report_against() { # report_against <mode> -> the report as text
        local port pid out
        exec 3< <(python3 "$fake" "$1")
        read -r port <&3
        pid=$(pgrep -f "$fake $1" | head -1)
        OC_URL="http://127.0.0.1:$port"
        out=$(report_proxy 2>&1)
        [ -n "$pid" ] && kill "$pid" 2>/dev/null
        exec 3<&-
        printf '%s' "$out"
    }

    out=$(report_against html)
    if printf '%s' "$out" | grep -q "route missing for: photos news notes admin"; then
        ok "no routes at all: every namespace is named as missing"
    else
        bad "no routes at all: got '$out'"
    fi
    if printf '%s' "$out" | grep -qF "Unexpected token '<'"; then
        ok "the report quotes the browser error the operator actually saw"
    else
        bad "the report does not mention the browser error"
    fi

    out=$(report_against json)
    if printf '%s' "$out" | grep -q "proxy OK: photos news notes admin" \
        && ! printf '%s' "$out" | grep -q "missing"; then
        ok "all routes published: says so and says nothing else"
    else
        bad "all routes published: got '$out'"
    fi

    out=$(report_against gw)
    if printf '%s' "$out" | grep -q "cannot reach http://127.0.0.1:8077" \
        && printf '%s' "$out" | grep -q "own container"; then
        ok "502 names the upstream and points at the container case"
    else
        bad "502: got '$out'"
    fi

    out=$(report_against mixed)
    if printf '%s' "$out" | grep -q "proxy OK: photos" \
        && printf '%s' "$out" | grep -q "route missing for: news notes admin"; then
        ok "a partial setup separates what works from what does not"
    else
        bad "partial setup: got '$out'"
    fi

    # Nothing listening. This must NOT read as a missing route: the public
    # hostname often does not resolve from the server itself.
    OC_URL="http://127.0.0.1:1"
    out=$(report_proxy 2>&1)
    if printf '%s' "$out" | grep -q "could not run from this host" \
        && ! printf '%s' "$out" | grep -q "route missing"; then
        ok "an unreachable URL is reported as unverifiable, not as missing"
    else
        bad "unreachable URL: got '$out'"
    fi
else
    printf 'skip python3 is not available: report_proxy not exercised end to end\n'
fi

printf '\n'
if [ "$failures" -ne 0 ]; then
    printf '%d failure(s)\n' "$failures"
    exit 1
fi
printf 'all good\n'
