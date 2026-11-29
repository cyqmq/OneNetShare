#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROXY_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_DIR="$(cd "$PROXY_DIR/.." && pwd)"
OUT_DIR="${1:-$PROXY_DIR/build/ipk}"
BIN_DIR="${BIN_DIR:-}"
GO="${GO:-go}"
REVISION="$(git -C "$REPO_DIR" rev-parse HEAD 2>/dev/null || printf dev)"

case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$(pwd)/$OUT_DIR" ;;
esac
if [ -n "$BIN_DIR" ]; then
  case "$BIN_DIR" in
    /*) ;;
    *) BIN_DIR="$(pwd)/$BIN_DIR" ;;
  esac
fi

mkdir -p "$OUT_DIR"
rm -f "$OUT_DIR"/onenetshare-hotspot-proxy_*.ipk "$OUT_DIR"/luci-app-onenetshare_*.ipk
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

targets=$(cat <<'EOF'
x86|i386_pentium4|386|||hotspot-proxy-linux-386
x64|x86_64|amd64|||hotspot-proxy-linux-amd64
armv5|arm_arm926ej-s|arm|5||hotspot-proxy-linux-arm5
armv7|arm_cortex-a7_neon-vfpv4|arm|7||hotspot-proxy-linux-arm7
arm64|aarch64_cortex-a53|arm64|||hotspot-proxy-linux-arm64
mipsle|mipsel_24kc|mipsle||hardfloat|hotspot-proxy-linux-mipsle
EOF
)

while IFS='|' read -r label arch goarch goarm gomips binary_name; do
  [ -n "$label" ] || continue
  binary="$WORK/$label-hotspot-proxy"
  if [ -n "$BIN_DIR" ] && [ -f "$BIN_DIR/$binary_name" ]; then
    cp "$BIN_DIR/$binary_name" "$binary"
  else
    build_env=(env GOOS=linux GOARCH="$goarch" CGO_ENABLED=0)
    [ -n "$goarm" ] && build_env+=("GOARM=$goarm")
    [ -n "$gomips" ] && build_env+=("GOMIPS=$gomips")
    (cd "$PROXY_DIR" && "${build_env[@]}" "$GO" build -ldflags "-X hotspot-proxy/internal/version.Revision=$REVISION" -o "$binary" ./cmd/hotspot-proxy)
  fi

  pkg="$WORK/$label"
  data="$pkg/data"
  control="$pkg/control"
  mkdir -p "$data/etc/hotspot-proxy" "$data/etc/init.d" "$data/etc/config" "$data/etc/uci-defaults" "$data/usr/bin" "$data/usr/lib/onenetshare" "$data/usr/share/doc/onenetshare" "$data/tmp/luci-staging/new/view" "$data/tmp/luci-staging/new/menu.d" "$data/tmp/luci-staging/new/acl.d" "$data/tmp/luci-staging/legacy/controller" "$data/tmp/luci-staging/legacy/view/onenetshare" "$data/tmp/luci-staging/legacy/model/cbi/onenetshare" "$control"

  cp "$binary" "$data/usr/bin/hotspot-proxy"
  cp "$PROXY_DIR/configs/config.json" "$data/etc/hotspot-proxy/config.json"
  cp "$PROXY_DIR/configs/managedroutes.json" "$data/etc/hotspot-proxy/managedroutes.json"
  cp "$PROXY_DIR/scripts/setup-openwrt.sh" "$data/usr/lib/onenetshare/setup-openwrt.sh"
  cp "$PROXY_DIR/scripts/setup-capture.sh" "$data/usr/lib/onenetshare/setup-capture.sh"
  cp "$PROXY_DIR/scripts/portal-block.sh" "$data/usr/lib/onenetshare/portal-block.sh"
  cp "$PROXY_DIR/scripts/run-proxy.sh" "$data/usr/lib/onenetshare/run-proxy.sh"
  cp "$PROXY_DIR/scripts/probe.sh" "$data/usr/lib/onenetshare/probe.sh"
  cp "$PROXY_DIR/scripts/watchdog.sh" "$data/usr/lib/onenetshare/watchdog.sh"
  cp "$PROXY_DIR/scripts/luci.sh" "$data/usr/lib/onenetshare/luci.sh"
  cp "$PROXY_DIR/scripts/campus-auth.sh" "$data/usr/lib/onenetshare/campus-auth.sh"
  cp "$PROXY_DIR/ipk/data/etc/init.d/hotspot-proxy" "$data/etc/init.d/hotspot-proxy"
  cp "$PROXY_DIR/ipk/data/etc/init.d/hotspot-proxy-watchdog" "$data/etc/init.d/hotspot-proxy-watchdog"
  cp "$PROXY_DIR/ipk/data/etc/init.d/onenetshare-campus-auth" "$data/etc/init.d/onenetshare-campus-auth"
  cp "$PROXY_DIR/ipk/data/etc/config/hotspot-proxy" "$data/etc/config/hotspot-proxy"
  cp "$REPO_DIR/openwrt/etc/uci-defaults/99-ttl-normalize" "$data/etc/uci-defaults/99-ttl-normalize"
  cp "$REPO_DIR/openwrt/etc/nftables.d/50-ttl-normalize.nft" "$data/usr/share/doc/onenetshare/50-ttl-normalize.nft.example"
  cp "$REPO_DIR/openwrt/ttl-normalize.sh" "$data/usr/bin/ttl-normalize.sh"
  cp "$REPO_DIR/openwrt/ttl-normalize.nft" "$data/etc/ttl-normalize.nft"
  cp "$REPO_DIR/README.md" "$data/usr/share/doc/onenetshare/README-project.md"
  cp "$PROXY_DIR/README.md" "$data/usr/share/doc/onenetshare/README-proxy.md"
  cp "$REPO_DIR/openwrt/README.md" "$data/usr/share/doc/onenetshare/README-openwrt.md"
  cp "$REPO_DIR/docs/校园网防共享调研与验证.md" "$data/usr/share/doc/onenetshare/校园网防共享调研与验证.md"
  cp "$PROXY_DIR/ipk/luci/rootfs-new/view/onenetshare.js" "$data/tmp/luci-staging/new/view/"
  cp "$PROXY_DIR/ipk/luci/rootfs-new/view/onenetshare-config.js" "$data/tmp/luci-staging/new/view/"
  cp "$PROXY_DIR/ipk/luci/rootfs-new/view/onenetshare-campus.js" "$data/tmp/luci-staging/new/view/"
  cp "$PROXY_DIR/ipk/luci/rootfs-new/view/onenetshare-campus-auth.js" "$data/tmp/luci-staging/new/view/"
  cp "$PROXY_DIR/ipk/luci/rootfs-new/menu.d/luci-app-onenetshare.json" "$data/tmp/luci-staging/new/menu.d/"
  cp "$PROXY_DIR/ipk/luci/rootfs-new/acl.d/luci-app-onenetshare.json" "$data/tmp/luci-staging/new/acl.d/"
  cp "$PROXY_DIR/ipk/luci/rootfs-legacy/controller/onenetshare.lua" "$data/tmp/luci-staging/legacy/controller/"
  cp "$PROXY_DIR/ipk/luci/rootfs-legacy/view/onenetshare/status.htm" "$data/tmp/luci-staging/legacy/view/onenetshare/"
  cp "$PROXY_DIR/ipk/luci/rootfs-legacy/view/onenetshare/campus.htm" "$data/tmp/luci-staging/legacy/view/onenetshare/"
  cp "$PROXY_DIR/ipk/luci/rootfs-legacy/view/onenetshare/campus-auth.htm" "$data/tmp/luci-staging/legacy/view/onenetshare/"
  cp "$PROXY_DIR/ipk/luci/rootfs-legacy/model/cbi/onenetshare/portal.lua" "$data/tmp/luci-staging/legacy/model/cbi/onenetshare/"

  chmod 0755 "$data/usr/bin/hotspot-proxy" "$data/usr/bin/ttl-normalize.sh" "$data/etc/init.d/hotspot-proxy" "$data/etc/init.d/hotspot-proxy-watchdog" "$data/etc/init.d/onenetshare-campus-auth" "$data/etc/uci-defaults/99-ttl-normalize" "$data/usr/lib/onenetshare/setup-openwrt.sh" "$data/usr/lib/onenetshare/setup-capture.sh" "$data/usr/lib/onenetshare/portal-block.sh" "$data/usr/lib/onenetshare/run-proxy.sh" "$data/usr/lib/onenetshare/probe.sh" "$data/usr/lib/onenetshare/watchdog.sh" "$data/usr/lib/onenetshare/luci.sh" "$data/usr/lib/onenetshare/campus-auth.sh"
  chmod 0644 "$data/etc/hotspot-proxy/config.json" "$data/etc/hotspot-proxy/managedroutes.json" "$data/etc/config/hotspot-proxy" "$data/etc/ttl-normalize.nft" "$data/usr/share/doc/onenetshare/50-ttl-normalize.nft.example"
  chmod 0644 "$data/tmp/luci-staging/new/view/onenetshare.js" "$data/tmp/luci-staging/new/view/onenetshare-config.js" "$data/tmp/luci-staging/new/view/onenetshare-campus.js" "$data/tmp/luci-staging/new/view/onenetshare-campus-auth.js" "$data/tmp/luci-staging/new/menu.d/luci-app-onenetshare.json" "$data/tmp/luci-staging/new/acl.d/luci-app-onenetshare.json" "$data/tmp/luci-staging/legacy/controller/onenetshare.lua" "$data/tmp/luci-staging/legacy/view/onenetshare/status.htm" "$data/tmp/luci-staging/legacy/view/onenetshare/campus.htm" "$data/tmp/luci-staging/legacy/view/onenetshare/campus-auth.htm" "$data/tmp/luci-staging/legacy/model/cbi/onenetshare/portal.lua"

  sed "s/@ARCH@/$arch/" "$PROXY_DIR/ipk/control/control.in" > "$control/control"
  cp "$PROXY_DIR/ipk/control/conffiles" "$control/conffiles"
  for script in postinst prerm postrm; do
    cp "$PROXY_DIR/ipk/control/$script" "$control/$script"
    chmod 0755 "$control/$script"
  done
  chmod 0644 "$control/control" "$control/conffiles"
  printf '2.0\n' > "$pkg/debian-binary"

  tar -czf "$pkg/control.tar.gz" -C "$control" .
  tar -czf "$pkg/data.tar.gz" -C "$data" .
  name="onenetshare-hotspot-proxy_1.0.0-1_${arch}.ipk"
  rm -f "$OUT_DIR/$name"
  (cd "$pkg" && ar rc "$OUT_DIR/$name" debian-binary control.tar.gz data.tar.gz)
  ar t "$OUT_DIR/$name" > /dev/null
  tar tzf "$pkg/control.tar.gz" > /dev/null
  tar tzf "$pkg/data.tar.gz" > /dev/null
  printf 'built %s\n' "$name"
done <<< "$targets"
