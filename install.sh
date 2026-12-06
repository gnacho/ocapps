#!/bin/sh
# install.sh - installs the ocapps backend and its web extensions on OpenCloud.
#
#   curl -fsSL https://raw.githubusercontent.com/gnacho/ocapps/main/install.sh | sh -s -- --url https://cloud.example.com
#
# Options:
#   --url URL            public OpenCloud URL (required, except with --dry-run)
#   --apps a,b,c         extensions to install (default: news,notes,ocphotos)
#   --no-extensions      backend only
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
APPS_DIR="/etc/opencloud/web/assets/apps"
SERVICE="opencloud"
UPDATER_URL="${UPDATER_URL:-}" # default: the script of the release being installed (see step 4)

OC_URL=""
APPS="news,notes,ocphotos"
WITH_EXTENSIONS=1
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

# ---------- uninstall ----------
if [ "$UNINSTALL" = 1 ]; then
  need_root
  say "== stopping and removing the service"
  run "systemctl disable --now opencloud-apps 2>/dev/null || true"
  run "rm -f '$UNIT'"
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

[ -n "$OC_URL" ] || { echo "error: missing --url (public OpenCloud URL)" >&2; usage; }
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

# 1. version and binary
if [ -z "$VERSION" ]; then
  api="https://api.github.com/repos/$REPO/releases/latest"
  VERSION=$(curl -fsSL "$api" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1)
  [ -n "$VERSION" ] || { echo "error: could not resolve the latest version" >&2; exit 1; }
fi
case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
plain="${VERSION#v}"
tarball="ocapps_${plain}_linux_${GOARCH}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"
say "   version: $VERSION"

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

# 4. extensions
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
  old_ifs=$IFS; IFS=','
  for app in $APPS; do
    IFS=$old_ifs
    [ -n "$app" ] || continue
    say "   - $app"
    run "'$HELPER' install '$app'"
    IFS=','
  done
  IFS=$old_ifs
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
else
  sleep 2
  systemctl is-active opencloud-apps || { echo "error: the service did not start (journalctl -u opencloud-apps)" >&2; exit 1; }
  curl -fsS -o /dev/null "http://$check_addr/readyz" && say "  readyz OK on $check_addr"
  if [ -x "$HELPER" ]; then "$HELPER" list || true; fi
  say ""
  say "Proxy still missing: publish /ocphotos-api/, /index.php/apps/news/, /index.php/apps/notes/,"
  say "both /ocs/v2.php/cloud/* and /ocapps-admin/ towards http://$check_addr."
fi
