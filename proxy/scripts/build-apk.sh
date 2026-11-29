#!/usr/bin/env bash
set -euo pipefail

RELEASE_DIR="${1:?usage: build-apk.sh <release-dir> <apk-tools-bin> [arch]}"
APK_BIN="${2:?usage: build-apk.sh <release-dir> <apk-tools-bin> [arch]}"
ARCH="${3:-aarch64_cortex-a53}"
PKG_NAME="onenetshare-hotspot-proxy"
PKG_VERSION="1.0.0-r3"
IPK="$RELEASE_DIR/${PKG_NAME}_1.0.0-1_${ARCH}.ipk"
OUT="$RELEASE_DIR/${PKG_NAME}_${PKG_VERSION}_${ARCH}.apk"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
VENDOR_DIR="${VENDOR_DIR:-$SCRIPT_DIR/../../assets/esurfingclient/$ARCH}"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/onenetshare-apk.${ARCH}.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT HUP INT TERM

[ -x "$APK_BIN" ] || { printf 'apk-tools not executable: %s\n' "$APK_BIN" >&2; exit 1; }
[ -f "$IPK" ] || { printf 'source ipk not found: %s\n' "$IPK" >&2; exit 1; }
[ -x "$VENDOR_DIR/esurfingclient" ] || { printf 'vendored esurfingclient not found: %s\n' "$VENDOR_DIR/esurfingclient" >&2; exit 1; }

mkdir -p "$WORK/data" "$WORK/control" "$WORK/scripts"
ar p "$IPK" data.tar.gz | tar -xz -C "$WORK/data"
ar p "$IPK" control.tar.gz | tar -xz -C "$WORK/control"
cp "$WORK/control/postinst" "$WORK/scripts/post-install"
cp "$WORK/control/prerm" "$WORK/scripts/pre-deinstall"
cp "$WORK/control/postrm" "$WORK/scripts/post-deinstall"
chmod 0755 "$WORK/scripts/post-install" "$WORK/scripts/pre-deinstall" "$WORK/scripts/post-deinstall"
chmod 0755 "$WORK/data/usr/bin/hotspot-proxy" "$WORK/data/usr/bin/ttl-normalize.sh" "$WORK/data/etc/init.d/hotspot-proxy" "$WORK/data/etc/init.d/hotspot-proxy-watchdog" "$WORK/data/etc/init.d/onenetshare-campus-auth" "$WORK/data/etc/uci-defaults/99-ttl-normalize" "$WORK/data/usr/lib/onenetshare/setup-openwrt.sh" "$WORK/data/usr/lib/onenetshare/setup-capture.sh" "$WORK/data/usr/lib/onenetshare/portal-block.sh" "$WORK/data/usr/lib/onenetshare/run-proxy.sh" "$WORK/data/usr/lib/onenetshare/probe.sh" "$WORK/data/usr/lib/onenetshare/watchdog.sh" "$WORK/data/usr/lib/onenetshare/luci.sh" "$WORK/data/usr/lib/onenetshare/campus-auth.sh"
chmod 0644 "$WORK/data/etc/hotspot-proxy/config.json" "$WORK/data/etc/hotspot-proxy/managedroutes.json" "$WORK/data/etc/config/hotspot-proxy" "$WORK/data/etc/ttl-normalize.nft" "$WORK/data/usr/share/doc/onenetshare/50-ttl-normalize.nft.example" "$WORK/data/tmp/luci-staging/new/view/onenetshare.js" "$WORK/data/tmp/luci-staging/new/view/onenetshare-config.js" "$WORK/data/tmp/luci-staging/new/view/onenetshare-campus.js" "$WORK/data/tmp/luci-staging/new/view/onenetshare-campus-auth.js" "$WORK/data/tmp/luci-staging/new/menu.d/luci-app-onenetshare.json" "$WORK/data/tmp/luci-staging/new/acl.d/luci-app-onenetshare.json" "$WORK/data/tmp/luci-staging/legacy/controller/onenetshare.lua" "$WORK/data/tmp/luci-staging/legacy/view/onenetshare/status.htm" "$WORK/data/tmp/luci-staging/legacy/view/onenetshare/campus.htm" "$WORK/data/tmp/luci-staging/legacy/view/onenetshare/campus-auth.htm" "$WORK/data/tmp/luci-staging/legacy/model/cbi/onenetshare/portal.lua"

mkdir -p "$WORK/data/usr/lib/onenetshare/esurfingclient" "$WORK/data/usr/share/doc/onenetshare/esurfingclient"
cp "$VENDOR_DIR/esurfingclient" "$WORK/data/usr/lib/onenetshare/esurfingclient/esurfingclient"
cp "$VENDOR_DIR/LICENSE" "$WORK/data/usr/share/doc/onenetshare/esurfingclient/LICENSE"
cp "$VENDOR_DIR/README.md" "$WORK/data/usr/share/doc/onenetshare/esurfingclient/README.md"
cp "$VENDOR_DIR/ESurfingClient.example.json" "$WORK/data/usr/share/doc/onenetshare/esurfingclient/ESurfingClient.example.json"
chmod 0755 "$WORK/data/usr/lib/onenetshare/esurfingclient/esurfingclient"
chmod 0644 "$WORK/data/usr/share/doc/onenetshare/esurfingclient/LICENSE" "$WORK/data/usr/share/doc/onenetshare/esurfingclient/README.md" "$WORK/data/usr/share/doc/onenetshare/esurfingclient/ESurfingClient.example.json"

if command -v unshare >/dev/null 2>&1 && unshare -Ur id -u >/dev/null 2>&1; then
  APK_RUN=(unshare -Ur -- "$APK_BIN")
else
  APK_RUN=("$APK_BIN")
fi

rm -f "$OUT"
"${APK_RUN[@]}" mkpkg \
  --info "name:${PKG_NAME}" \
  --info "version:${PKG_VERSION}" \
  --info "description:Transparent proxy and DeviceForge gateway tool for OpenWrt and iStoreOS, with bundled ESurfingClient" \
  --info "url:https://github.com/cyqmq/OneNetShare" \
  --info "arch:${ARCH}" \
  --info "license:UNKNOWN" \
  --info "origin:https://github.com/cyqmq/OneNetShare" \
  --info "maintainer:OneNetShare" \
  --info "depends:libc luci-base openssl-util" \
  --info "tags:openwrt:section=net" \
  --files "$WORK/data" \
  --script "post-install:$WORK/scripts/post-install" \
  --script "pre-deinstall:$WORK/scripts/pre-deinstall" \
  --script "post-deinstall:$WORK/scripts/post-deinstall" \
  --output "$OUT"

"$APK_BIN" verify --allow-untrusted "$OUT"
python3 - "$OUT" <<'PY'
import sys
from pathlib import Path
data = Path(sys.argv[1]).read_bytes()
if data[:4] != b'ADBd':
    raise SystemExit('not an APK v3 package')
PY
printf 'built %s\n' "$OUT"
