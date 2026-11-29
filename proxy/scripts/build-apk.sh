#!/usr/bin/env bash
set -euo pipefail

RELEASE_DIR="${1:?usage: build-apk.sh <release-dir> <apk-tools-bin> [arch]}"
APK_BIN="${2:?usage: build-apk.sh <release-dir> <apk-tools-bin> [arch]}"
ARCH="${3:-aarch64_cortex-a53}"
PKG_NAME="onenetshare-hotspot-proxy"
IPK="$RELEASE_DIR/${PKG_NAME}_1.0.0-1_${ARCH}.ipk"
OUT="$RELEASE_DIR/${PKG_NAME}_1.0.0-r1_${ARCH}.apk"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/onenetshare-apk.${ARCH}.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT HUP INT TERM

[ -x "$APK_BIN" ] || { printf 'apk-tools not executable: %s\n' "$APK_BIN" >&2; exit 1; }
[ -f "$IPK" ] || { printf 'source ipk not found: %s\n' "$IPK" >&2; exit 1; }

mkdir -p "$WORK/data" "$WORK/control" "$WORK/scripts"
ar p "$IPK" data.tar.gz | tar -xz -C "$WORK/data"
ar p "$IPK" control.tar.gz | tar -xz -C "$WORK/control"
cp "$WORK/control/postinst" "$WORK/scripts/post-install"
cp "$WORK/control/prerm" "$WORK/scripts/pre-deinstall"
cp "$WORK/control/postrm" "$WORK/scripts/post-deinstall"
chmod 0755 "$WORK/scripts/post-install" "$WORK/scripts/pre-deinstall" "$WORK/scripts/post-deinstall"

if command -v unshare >/dev/null 2>&1 && unshare -Ur id -u >/dev/null 2>&1; then
  APK_RUN=(unshare -Ur -- "$APK_BIN")
else
  APK_RUN=("$APK_BIN")
fi

rm -f "$OUT"
"${APK_RUN[@]}" mkpkg \
  --info "name:${PKG_NAME}" \
  --info "version:1.0.0-r1" \
  --info "description:Transparent proxy and DeviceForge gateway tool for OpenWrt and iStoreOS" \
  --info "url:https://github.com/cyqmq/OneNetShare" \
  --info "arch:${ARCH}" \
  --info "license:UNKNOWN" \
  --info "origin:https://github.com/cyqmq/OneNetShare" \
  --info "maintainer:OneNetShare" \
  --info "depends:libc luci-base" \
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
