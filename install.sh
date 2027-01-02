#!/bin/sh
# install.sh - installs the ocapps backend and its web extensions on OpenCloud.
#
#   curl -fsSL https://raw.githubusercontent.com/gnacho/ocapps/main/install.sh | sh -s -- --url https://cloud.example.com
#
# Options:
#   --url URL            public OpenCloud URL (required, except with --dry-run)
#   --apps a,b,c         extensions to install (default: news,notes,ocphotos)
#   --no-extensions      backend only
#   --no-auto-update     do not install new releases automatically
#   --notify-mail ADDR   send the result of each update to this address
#   --admin-token TOK    enables the extensions panel (/ocapps-admin/)
#   --listen ADDR        listen address written to the env (default: 127.0.0.1:8077)
#   --version vX.Y.Z     binary version (default: latest release)
#   --dry-run            shows what it would do, without touching anything
#   --uninstall          stops and removes the service (keeps /var/lib/ocapps)
#   --purge              like --uninstall, and deletes the data as well
#
# Requirements: root, curl, tar, systemd. It installs no system dependencies.

set -eu

REPO="gnacho/ocapps"
APP_USER="ocapps"
BIN="/usr/local/bin/ocapps"
ETC="/etc/ocapps"
UNIT="/etc/systemd/system/opencloud-apps.service"
HELPER="/usr/local/sbin/ocapps-ext"
UPDATE_BIN="/usr/local/sbin/ocapps-update"
APPS_DIR="/etc/opencloud/web/assets/apps"
SERVICE="opencloud"
UPDATER_URL="${UPDATER_URL:-}" # default: the script of the release being installed (see step 4)

OC_URL=""
APPS="news,notes,ocphotos"
WITH_EXTENSIONS=1
AUTO_UPDATE=1
NOTIFY_MAIL=""
ADMIN_TOKEN=""
LISTEN="127.0.0.1:8077"
VERSION=""
DRY_RUN=0
UNINSTALL=0
PURGE=0

usage() {
  sed -n '3,21p' "$0" | sed 's/^# \{0,1\}//'
  exit "${1:-1}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --url) shift; OC_URL="${1:-}" ;;
    --url=*) OC_URL="${1#*=}" ;;
    --apps) shift; APPS="${1:-}" ;;
    --apps=*) APPS="${1#*=}" ;;
    --no-extensions) WITH_EXTENSIONS=0 ;;
    --no-auto-update) AUTO_UPDATE=0 ;;
    --notify-mail) shift; NOTIFY_MAIL="${1:-}" ;;
    --admin-token) shift; ADMIN_TOKEN="${1:-}" ;;
    --admin-token=*) ADMIN_TOKEN="${1#*=}" ;;
    --listen) shift; LISTEN="${1:-}" ;;
    --listen=*) LISTEN="${1#*=}" ;;
    --version) shift; VERSION="${1:-}" ;;
    --version=*) VERSION="${1#*=}" ;;
    --dry-run) DRY_RUN=1 ;;
    --uninstall) UNINSTALL=1 ;;
    --purge) UNINSTALL=1; PURGE=1 ;;
    -h|--help) usage 0 ;;
    *) echo "unknown option: $1" >&2; usage ;;
  esac
  shift
done

say() { printf '%s\n' "$*"; }
run() {
  if [ "$DRY_RUN" = 1 ]; then
    printf '  [dry-run] %s\n' "$*"
  else
    eval "$@"
  fi
}

need_root() {
  [ "$DRY_RUN" = 1 ] && return 0   # dry-run touches nothing on the system
  [ "$(id -u)" = 0 ] || { echo "error: run as root" >&2; exit 1; }
}

need() { command -v "$1" >/dev/null 2>&1 || { echo "error: missing $1" >&2; exit 1; }; }

# ---------- proxy probe (#176) ----------
# BEGIN proxy-probe: the test extracts everything up to END proxy-probe and
# evals it, because this file is served to `sh` through a pipe and cannot
# source a second one. Moving these markers breaks install_proxy_probe_test.sh
# loudly, which is the point.
#
# classify_probe turns one curl result into a verdict. Pure on purpose: no
# network, no globals, so every branch is reachable from a test.
#   $1  HTTP status, "000" when curl never got an answer
#   $2  Content-Type as reported by curl, any case
# ->  published | missing | unreachable | offline | unknown
classify_probe() {
  _cp_type=$(printf '%s' "${2:-}" | tr '[:upper:]' '[:lower:]')
  case "${1:-}" in
    000|"")
      # Nothing answered. This is NOT evidence that the route is missing: the
      # public hostname often does not resolve from the server itself
      # (split-horizon DNS), and calling that a failure would be a confident
      # wrong answer where the old unconditional line was merely vague.
      echo offline; return ;;
    502|503|504)
      # The proxy is there and published this path, but it cannot reach the
      # upstream address. This is the container case of ocphotos#163.
      echo unreachable; return ;;
  esac
  case "$_cp_type" in
    *application/json*)
      # Reached ocapps: 401 with no session is the healthy answer, and any
      # other JSON still proves the request got past the web UI.
      echo published ;;
    *text/html*)
      # Fell through to the OpenCloud web UI, which answers its index.html to
      # anything it does not know. The browser then parses '<' as JSON.
      echo missing ;;
    *)
      echo unknown ;;
  esac
}

# probe_paths lists the namespaces worth probing, one "label path" pair per
# line. Each path answers without a session, so the probe never carries
# credentials.
probe_paths() {
  cat <<'PATHS'
photos /ocphotos-api/api/stats
news /index.php/apps/news/api/v1-3/folders
notes /index.php/apps/notes/api/v1/notes
admin /ocapps-admin/api/extensions
PATHS
}

# probe_one performs the request and prints "<status> <content-type>".
# Redirects are not followed: curl does not follow them unless asked, and a
# redirect off the host is not an answer about our route.
probe_one() {
  curl -sS -o /dev/null -m 10 -w '%{http_code} %{content_type}' "$1" 2>/dev/null \
    || printf '000 '
}
# END proxy-probe

# report_proxy probes every namespace and says what it found. Until #176 this
# step printed "Proxy still missing" unconditionally, on every run, including
# the ones where it had been published for months: a line that always appears
# is a line nobody reads, and ocphotos#163 was eight days of diagnosing by hand
# what the installer already had everything it needed to answer.
report_proxy() {
  _rp_missing=""; _rp_unreachable=""; _rp_offline=""; _rp_unknown=""; _rp_ok=""
  for _rp_pair in $(probe_paths | tr ' ' ':'); do
    _rp_label=${_rp_pair%%:*}
    _rp_path=${_rp_pair#*:}
    # shellcheck disable=SC2046  # splitting "<status> <content-type>" is the point
    set -- $(probe_one "$OC_URL$_rp_path")
    case "$(classify_probe "${1:-000}" "${2:-}")" in
      published)   _rp_ok="$_rp_ok $_rp_label" ;;
      missing)     _rp_missing="$_rp_missing $_rp_label" ;;
      unreachable) _rp_unreachable="$_rp_unreachable $_rp_label" ;;
      offline)     _rp_offline="$_rp_offline $_rp_label" ;;
      *)           _rp_unknown="$_rp_unknown $_rp_label (HTTP ${1:-?})" ;;
    esac
  done

  if [ -n "$_rp_offline" ]; then
    # Deliberately not reported as a missing route: the public hostname often
    # does not resolve from the server itself, and a confident wrong answer
    # would be worse than the vague line this replaced.
    say "Proxy check could not run from this host ($OC_URL did not answer:$_rp_offline)."
    say "Verify it from a browser, or publish the routes listed in deploy/README.md."
    return 0
  fi

  [ -n "$_rp_ok" ] && say "  proxy OK:$_rp_ok"
  if [ -n "$_rp_unreachable" ]; then
    say "Proxy publishes$_rp_unreachable but cannot reach http://$check_addr."
    say "If the proxy runs in its own container, that address is the container's"
    say "own loopback. Bind ocapps to 0.0.0.0 and proxy to the host address, or"
    say "put both on the same network and use the service name."
  fi
  if [ -n "$_rp_missing" ]; then
    say "Proxy route missing for:$_rp_missing (the web UI answered its index.html,"
    say "which is what makes the browser report \"Unexpected token '<'\")."
    say "Publish /ocphotos-api/, /index.php/apps/news/, /index.php/apps/notes/,"
    say "both /ocs/v2.php/cloud/* and /ocapps-admin/ towards http://$check_addr."
    say "Routes and the reason the strip is gone: deploy/README.md"
  fi
  [ -n "$_rp_unknown" ] && say "Proxy check inconclusive for:$_rp_unknown"
  return 0
}

# ---------- uninstall ----------
if [ "$UNINSTALL" = 1 ]; then
  need_root
  say "== stopping and removing the service"
  run "systemctl disable --now ocapps-update.timer ocapps-update-recover.service 2>/dev/null || true"
  run "systemctl disable --now opencloud-apps 2>/dev/null || true"
  run "rm -f '$UNIT' '$UPDATE_BIN' /etc/systemd/system/ocapps-update.service /etc/systemd/system/ocapps-update.timer /etc/systemd/system/ocapps-update-recover.service"
  run "systemctl daemon-reload"
  run "rm -f '$BIN'"
  say "  kept: $ETC, /var/lib/ocapps and $HELPER"
  if [ "$PURGE" = 1 ]; then
    say "== --purge: deleting data and configuration"
    run "rm -rf '$ETC' /var/lib/ocapps"
  fi
  say "done. Deployed extensions are NOT touched: remove them from $APPS_DIR."
  exit 0
fi

# ---------- install ----------
need_root
need curl
need tar

URL_PLACEHOLDER=0
if [ -z "$OC_URL" ]; then
  if [ "$DRY_RUN" = 1 ]; then
    # The usage text promises --url is not needed with --dry-run (#179): a
    # placeholder keeps the printed commands readable without asking for a
    # target that a dry run never contacts.
    OC_URL="https://cloud.example.com"
    URL_PLACEHOLDER=1
  else
    echo "error: missing --url (public OpenCloud URL)" >&2
    usage
  fi
fi
case "$OC_URL" in http://*|https://*) ;; *) echo "error: --url must start with http(s)://" >&2; exit 1 ;; esac
OC_URL="${OC_URL%/}"
case "$LISTEN" in *:*) ;; *) echo "error: --listen must be host:port" >&2; exit 1 ;; esac


arch=$(uname -m)
case "$arch" in
  x86_64|amd64) GOARCH=amd64 ;;
  aarch64|arm64) GOARCH=arm64 ;;
  *) echo "error: unsupported architecture: $arch" >&2; exit 1 ;;
esac

say "== ocapps at $OC_URL ($GOARCH)$([ "$DRY_RUN" = 1 ] && echo ' [dry-run]')"
[ "$URL_PLACEHOLDER" = 1 ] && say "   no --url given: using $OC_URL as a placeholder"

# 1. version and binary
if [ -z "$VERSION" ]; then
  if [ "$DRY_RUN" = 1 ]; then
    # A dry run touches nothing, the network included (#182): asking the GitHub
    # API for the latest release made the printed probe depend on an
    # unauthenticated request that can be rate limited.
    VERSION="latest"
  else
    api="https://api.github.com/repos/$REPO/releases/latest"
    VERSION=$(curl -fsSL "$api" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1)
    [ -n "$VERSION" ] || { echo "error: could not resolve the latest version" >&2; exit 1; }
  fi
fi
if [ "$VERSION" != latest ]; then
  case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
fi
plain="${VERSION#v}"
tarball="ocapps_${plain}_linux_${GOARCH}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"
say "   version: $VERSION$([ "$VERSION" = latest ] && echo ' (resolved on a real run)')"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
if [ "$DRY_RUN" = 0 ]; then
  curl -fsSL -o "$tmp/$tarball" "$base/$tarball"
  curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt"
  ( cd "$tmp" && grep " $tarball\$" checksums.txt | sha256sum -c - ) || {
    echo "error: checksum mismatch" >&2; exit 1; }
  tar xzf "$tmp/$tarball" -C "$tmp"
fi

# 2. user, binary and environment
say "== user and binary"
if ! id "$APP_USER" >/dev/null 2>&1; then
  run "useradd --system --user-group --home-dir /var/lib/ocapps --shell /usr/sbin/nologin $APP_USER"
fi
if [ "$DRY_RUN" = 0 ]; then
  install -m 755 -o root -g root "$tmp/ocapps" "$BIN"
else
  say "  [dry-run] install -m 755 ocapps $BIN"
fi

say "== environment in $ETC/env"
run "install -d -m 750 -o root -g $APP_USER '$ETC'"
if [ -f "$ETC/env" ]; then
  say "  already exists, left untouched (check OCAPPS_OPENCLOUD_URL and OCAPPS_LISTEN_ADDR by hand)"
  run "sed -i 's|^OCAPPS_OPENCLOUD_URL=.*|OCAPPS_OPENCLOUD_URL=$OC_URL|' '$ETC/env'"
else
  [ "$DRY_RUN" = 1 ] && say "  [dry-run] write $ETC/env"
  if [ "$DRY_RUN" = 0 ]; then
    cat > "$ETC/env" <<EOF
OCAPPS_OPENCLOUD_URL=$OC_URL
OCAPPS_LISTEN_ADDR=$LISTEN
OCAPPS_DATA_DIR=/var/lib/ocapps
OCAPPS_LOG_LEVEL=info
OCAPPS_AUTH_MODE=opencloud
OCAPPS_NEWS_PUBLIC_URL=$OC_URL/index.php/apps/news/api/v1-3
OCAPPS_NEWS_RETENTION_DAYS=90
OCAPPS_PHOTOS_SCAN_ROOT=Fotos
OCAPPS_PHOTOS_SCAN_EVERY=30m
EOF
    [ -n "$ADMIN_TOKEN" ] && printf 'OCAPPS_ADMIN_TOKEN=%s\n' "$ADMIN_TOKEN" >> "$ETC/env"
    chown "root:$APP_USER" "$ETC/env"
    chmod 640 "$ETC/env"
  fi
fi

# 3. systemd unit
say "== systemd service"
if [ "$DRY_RUN" = 0 ]; then
  cat > "$UNIT" <<'EOF'
[Unit]
Description=OpenCloud Apps (news+notes+photos unified backend)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ocapps
Group=ocapps
EnvironmentFile=/etc/ocapps/env
ExecStart=/usr/local/bin/ocapps
Restart=on-failure
RestartSec=3
StateDirectory=ocapps
StateDirectoryMode=0700
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/ocapps
NoNewPrivileges=false

[Install]
WantedBy=multi-user.target
EOF
fi
run "systemctl daemon-reload"
run "systemctl enable --now opencloud-apps"

# 4. extensions. One that fails does not stop the rest of the installation.
FAILED_APPS=""
if [ "$WITH_EXTENSIONS" = 1 ] && [ -n "$APPS" ]; then
  say "== updater and extensions ($APPS)"
  # The helper runs as root: take it from the same tag as the binary that was
  # just checksum-verified, never from the moving main branch.
  # Refreshed on every install, not only when missing: a server upgraded from an
  # older release would otherwise keep the old helper, which does not verify
  # the asset digest before unpacking the zip as root.
  [ -n "$UPDATER_URL" ] || UPDATER_URL="https://raw.githubusercontent.com/$REPO/$VERSION/deploy/extensions-updater.sh"
  if [ "$DRY_RUN" = 1 ]; then
    run "curl -fsSL --proto '=https' -o '$HELPER' '$UPDATER_URL' && chmod 755 '$HELPER'"
  else
    helper_tmp=$(mktemp)
    if ! curl -fsSL --proto '=https' -o "$helper_tmp" "$UPDATER_URL"; then
      if [ -x "$HELPER" ]; then
        say "   helper download failed, keeping the installed one"
      else
        echo "error: cannot fetch the updater helper" >&2
        exit 1
      fi
    elif ! cmp -s "$helper_tmp" "$HELPER"; then
      install -m 755 -o root -g root "$helper_tmp" "$HELPER"
      say "   helper updated from $VERSION"
    fi
    rm -f "$helper_tmp"
  fi
  if [ "$DRY_RUN" = 0 ]; then
    [ -f "$ETC/extensions.conf" ] || printf '%s\n' \
      "news|gnacho/ocnews|^news-[0-9.]+\\.zip\$" \
      "notes|gnacho/ocnotes|^notes-[0-9.]+\\.zip\$" \
      "ocphotos|gnacho/ocphotos|^ocphotos-[0-9.]+\\.zip\$" > "$ETC/extensions.conf"
  fi
  # A new OpenCloud may not have the directory of the web apps yet.
  if [ -d /etc/opencloud ]; then run "mkdir -p '${OCAPPS_EXT_APPS_DIR:-/etc/opencloud/web/assets/apps}'"; fi
  old_ifs=$IFS; IFS=','
  for app in $APPS; do
    IFS=$old_ifs
    [ -n "$app" ] || continue
    say "   - $app"
    if ! run "'$HELPER' install '$app'"; then
      say "   $app failed, going on with the rest"
      FAILED_APPS="$FAILED_APPS $app"
    fi
    IFS=','
  done
  IFS=$old_ifs
fi

# 5. automatic updates, on unless --no-auto-update
say "== automatic updates"
if [ "$AUTO_UPDATE" = 0 ]; then
  run "systemctl disable --now ocapps-update.timer ocapps-ext-update.timer 2>/dev/null || true"
  say "   disabled"
else
  raw="https://raw.githubusercontent.com/$REPO/$VERSION/deploy"
  units="ocapps-update.service ocapps-update.timer ocapps-update-recover.service"
  timers="ocapps-update.timer"
  if [ -x "$HELPER" ] || { [ "$DRY_RUN" = 1 ] && [ "$WITH_EXTENSIONS" = 1 ]; }; then
    units="$units ocapps-ext-update.service ocapps-ext-update.timer"
    timers="$timers ocapps-ext-update.timer"
  fi
  fetched=1
  for f in ocapps-update.sh $units; do
    run "curl -fsSL --proto '=https' -o '$tmp/$f' '$raw/$f'" || { fetched=0; break; }
  done
  if [ "$fetched" = 1 ]; then
    run "install -m 755 -o root -g root '$tmp/ocapps-update.sh' '$UPDATE_BIN'"
    for f in $units; do run "install -m 644 -o root -g root '$tmp/$f' /etc/systemd/system/"; done
    if [ -n "$NOTIFY_MAIL" ]; then
      if [ "$DRY_RUN" = 1 ]; then
        say "  [dry-run] OCAPPS_UPDATE_MAIL_TO=$NOTIFY_MAIL in $ETC/update.conf"
      else
        touch "$ETC/update.conf"
        sed -i '/^OCAPPS_UPDATE_MAIL_TO=/d' "$ETC/update.conf"
        printf 'OCAPPS_UPDATE_MAIL_TO=%s\n' "$NOTIFY_MAIL" >> "$ETC/update.conf"
      fi
    fi
    run "systemctl daemon-reload"
    run "systemctl enable --now $timers"
    run "systemctl enable ocapps-update-recover.service"
  else
    # Releases before 0.1.41 do not have these files.
    say "   not available for $VERSION, skipped"
  fi
fi

say ""
say "== check"
# The port comes from the env file, so a run that found an existing one
# (installed with another --listen) is checked where it really listens.
check_addr=$(sed -n 's|^OCAPPS_LISTEN_ADDR=||p' "$ETC/env" 2>/dev/null | tail -1)
[ -n "$check_addr" ] || check_addr="$LISTEN"
case "$check_addr" in
  0.0.0.0:*) check_addr="127.0.0.1:${check_addr#0.0.0.0:}" ;;
  \[::\]:*) check_addr="[::1]:${check_addr#\[::\]:}" ;;
  *:*) ;;
  *) check_addr="127.0.0.1:${check_addr##*:}" ;;
esac
if [ "$DRY_RUN" = 1 ]; then
  say "  [dry-run] systemctl is-active opencloud-apps && curl -f http://$check_addr/readyz"
  probe_paths | while read -r label path; do
    say "  [dry-run] curl -sS -o /dev/null '$OC_URL$path'   # $label"
  done
else
  sleep 2
  systemctl is-active opencloud-apps || { echo "error: the service did not start (journalctl -u opencloud-apps)" >&2; exit 1; }
  curl -fsS -o /dev/null "http://$check_addr/readyz" && say "  readyz OK on $check_addr"
  if [ -x "$HELPER" ]; then "$HELPER" list || true; fi
  say ""
  report_proxy
fi

if [ -n "$FAILED_APPS" ]; then
  say ""
  echo "error: ocapps is installed, but these extensions failed:$FAILED_APPS" >&2
  echo "       See the messages above. Try again with: ocapps-ext install <app>" >&2
  exit 1
fi
