// ipk-build 打包 OneNetShare 为 OpenWrt ipk（ar = debian-binary + control.tar.gz + data.tar.gz）。
// 用法（repo 根）：
//
//	go run ./proxy/cmd/ipk-build -bin proxy/build/hotspot-proxy-linux-arm64 \
//	    -n1 openwrt/n1 -arch aarch64_cortex-a53 -version 1.0.0 -out openwrt/n1/oneshare-proxy.ipk
//
// 两种变体（-variant）：
//   - nft（默认）：OpenWrt 22.03+ / iStoreOS 25.x（fw4 + nftables），携带 /etc/nftables.d/*.nft，
//     依赖 nftables, ip-full, luci-compat。
//   - iptables：OpenWrt 21.02（fw3 + iptables，如 Redmi AX3000 ipq50xx/arm），携带
//     /etc/oneshare/oneshare-iptables.sh，不装 nft 文件，依赖 iptables, iptables-mod-ipopt。
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	bin := flag.String("bin", "build/hotspot-proxy-linux-arm64", "目标架构二进制路径")
	n1 := flag.String("n1", "openwrt/n1", "打包配置目录（config.json/oneshare.init/postinst/luci 等）")
	arch := flag.String("arch", "aarch64_cortex-a53", "OpenWrt 架构")
	version := flag.String("version", "1.0.0", "包版本")
	variant := flag.String("variant", "nft", "防火墙变体：nft（fw4/22.03+）或 iptables（fw3/21.02）")
	depends := flag.String("depends", "", "覆盖 control 的 Depends（空=按 variant 默认）")
	out := flag.String("out", "", "输出 ipk 路径（空=自动）")
	flag.Parse()

	if *out == "" {
		*out = filepath.Join(*n1, fmt.Sprintf("oneshare-proxy_%s_%s.ipk", *version, *arch))
	}
	useIPT := *variant == "iptables"
	if *depends == "" {
		if useIPT {
			*depends = "libc, iptables, iptables-mod-ipopt"
		} else {
			*depends = "libc, nftables, ip-full, luci-compat"
		}
	}
	desc := "OneNetShare transparent proxy + anti-detect (UA/headers/TTL/QUIC) with LuCI page."
	if useIPT {
		desc = "OneNetShare transparent proxy + anti-detect (UA/headers/TTL/QUIC) for OpenWrt 21.02 (fw3/iptables), with LuCI page."
	}

	// ---- control.tar.gz ----
	control := fmt.Sprintf(`Package: oneshare-proxy
Version: %s
Depends: %s
Source: OneNetShare
Section: net
Architecture: %s
Maintainer: OneNetShare
Description: %s
`, *version, *depends, *arch, desc)
	postinst, _ := os.ReadFile(filepath.Join(*n1, "postinst"))
	prerm, _ := os.ReadFile(filepath.Join(*n1, "prerm"))
	postrm, _ := os.ReadFile(filepath.Join(*n1, "postrm"))
	// conffiles：升级时保留用户改过的配置（账号密码等），opkg 会把新配置写成 .opkg-dist
	controlTar := buildTarGz([]tarEntry{
		{"./control", []byte(control), 0644},
		{"./conffiles", []byte("/etc/oneshare/config.json\n"), 0644},
		{"./postinst", postinst, 0755},
		{"./prerm", prerm, 0755},
		{"./postrm", postrm, 0755},
	})

	// ---- data.tar.gz ----
	binData, err := os.ReadFile(*bin)
	if err != nil {
		fatal("read binary: %v", err)
	}
	cfgData, err := os.ReadFile(filepath.Join(*n1, "config.json"))
	if err != nil {
		fatal("read config.json: %v", err)
	}
	initData, _ := os.ReadFile(filepath.Join(*n1, "oneshare.init"))
	ctrlData, _ := os.ReadFile(filepath.Join(*n1, "luci", "controller", "oneshare.lua"))
	viewData, _ := os.ReadFile(filepath.Join(*n1, "luci", "view", "oneshare.htm"))

	entries := []tarEntry{
		{"./usr/bin/oneshare-proxy", binData, 0755},
		{"./etc/init.d/oneshare", initData, 0755},
		{"./etc/oneshare/config.json", cfgData, 0644},
		{"./usr/lib/lua/luci/controller/oneshare.lua", ctrlData, 0644},
		{"./usr/lib/lua/luci/view/oneshare.htm", viewData, 0644},
	}
	if useIPT {
		iptData, ierr := os.ReadFile(filepath.Join(*n1, "oneshare-iptables.sh"))
		if ierr != nil {
			fatal("read oneshare-iptables.sh: %v", ierr)
		}
		entries = append(entries, tarEntry{"./etc/oneshare/oneshare-iptables.sh", iptData, 0755})
	} else {
		redirData, _ := os.ReadFile(filepath.Join(*n1, "redirect.nft"))
		ttlData, _ := os.ReadFile(filepath.Join(*n1, "ttl.nft"))
		quicData, _ := os.ReadFile(filepath.Join(*n1, "quic2tcp.nft"))
		entries = append(entries,
			tarEntry{"./etc/nftables.d/oneshare-redirect.nft", redirData, 0644},
			tarEntry{"./etc/nftables.d/oneshare-ttl.nft", ttlData, 0644},
			tarEntry{"./etc/nftables.d/oneshare-quic2tcp.nft", quicData, 0644},
		)
	}
	dataTar := buildTarGz(entries)

	// ---- ar 归档 ----
	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	writeArMember(&ar, "debian-binary", []byte("2.0\n"))
	writeArMember(&ar, "control.tar.gz", controlTar)
	writeArMember(&ar, "data.tar.gz", dataTar)

	if err := os.WriteFile(*out, ar.Bytes(), 0644); err != nil {
		fatal("write ipk: %v", err)
	}
	fmt.Printf("OK ipk = %s (%d bytes, arch=%s, version=%s, variant=%s, depends=%s)\n", *out, ar.Len(), *arch, *version, *variant, *depends)
}

type tarEntry struct {
	name string
	data []byte
	mode int64
}

func buildTarGz(entries []tarEntry) []byte {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	now := time.Now()
	for _, e := range entries {
		_ = tw.WriteHeader(&tar.Header{
			Name:    e.name,
			Mode:    e.mode,
			Size:    int64(len(e.data)),
			ModTime: now,
		})
		_, _ = tw.Write(e.data)
	}
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}

// writeArMember 写一个 GNU ar 成员（60 字节头 + data + 偶数字节补 \n）。
func writeArMember(w *bytes.Buffer, name string, data []byte) {
	if !strings.HasSuffix(name, "/") {
		name += "/"
	}
	now := time.Now().Unix()
	hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n", name, now, 0, 0, 0644, len(data))
	// 长度恰好 60 字节；若 name 超过 16 字节会破坏格式，这里截断保护。
	if len(hdr) != 60 {
		// 按字段定长重新拼（截断 name 到 15 + "/"）
		n := name
		if len(n) > 16 {
			n = n[:15] + "/"
		}
		hdr = fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n", n, now, 0, 0, 0644, len(data))
	}
	w.WriteString(hdr)
	w.Write(data)
	if len(data)%2 == 1 {
		w.WriteByte('\n')
	}
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "ipk-build: "+format+"\n", a...)
	os.Exit(1)
}
