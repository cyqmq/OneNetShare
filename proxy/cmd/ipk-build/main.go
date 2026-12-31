// ipk-build 打包 OneNetShare 为 OpenWrt ipk。
// 格式：gzip 压缩的 tar（不是 Debian .deb 的 ar 归档！），外层 tar 包含
// ./debian-binary（内容 "2.0\n"）、./control.tar.gz、./data.tar.gz。
// opkg-lede 的 deb_extract/get_header_tar 直接按 gzip+tar 读取外层；若用 ar 格式，
// opkg 无法解出 control，得到空 control 后包名字段为 NULL，会在安装早期 SIGSEGV（exit 139）。
// 用法（repo 根）：
//
//	go run ./proxy/cmd/ipk-build -bin proxy/build/hotspot-proxy-linux-arm64 \
//	    -n1 openwrt/n1 -arch aarch64_cortex-a53 -version 1.0.0 -out openwrt/n1/oneshare-proxy.ipk
//
// 两种变体（-variant）：
//   - nft（默认）：OpenWrt 22.03+ / iStoreOS 25.x（fw4 + nftables），携带 /etc/nftables.d/*.nft，
//     依赖 nftables, ip-full, luci-compat。
//   - iptables：OpenWrt 21.02（fw3 + iptables，如 Redmi AX3000 ipq50xx/arm），携带
//     /etc/oneshare/oneshare-iptables.sh，不装 nft 文件，只硬依赖 libc。
//     iptables-mod-ipopt（TTL 归一化）改为可选推荐：很多 21.02/定制固件源里没有该包，
//     若写进 Depends 会导致 opkg 直接拒装；缺失时仍可安装，仅 TTL 项 WARN。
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
			// 不硬依赖 iptables-mod-ipopt：固件软件源缺该包时 opkg 会以
			// "cannot find dependency ... / incompatible with the architectures" 拒装。
			*depends = "libc"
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
	controlTar := buildTarGz(withDirs([]tarEntry{
		{"./control", []byte(control), 0644},
		{"./conffiles", []byte("/etc/oneshare/config.json\n"), 0644},
		{"./postinst", postinst, 0755},
		{"./prerm", prerm, 0755},
		{"./postrm", postrm, 0755},
	}))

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
	dataTar := buildTarGz(withDirs(entries))

	// ---- 外层 gzip tar（OpenWrt ipk 格式）----
	// 与官方 opkg-build 产物一致：./debian-binary、./data.tar.gz、./control.tar.gz 均为普通文件 0644。
	outerTar := buildTarGz([]tarEntry{
		{"./debian-binary", []byte("2.0\n"), 0644},
		{"./control.tar.gz", controlTar, 0644},
		{"./data.tar.gz", dataTar, 0644},
	})
	if err := os.WriteFile(*out, outerTar, 0644); err != nil {
		fatal("write ipk: %v", err)
	}
	fmt.Printf("OK ipk = %s (%d bytes, arch=%s, version=%s, variant=%s, depends=%s)\n", *out, len(outerTar), *arch, *version, *variant, *depends)
}

type tarEntry struct {
	name string
	data []byte
	mode int64
}

// 目录项约定：name 以 "/" 结尾且 data 为 nil（普通文件不以 "/" 结尾）。
func (e tarEntry) isDir() bool { return strings.HasSuffix(e.name, "/") }

// withDirs 像官方 opkg-build 一样在 tar 中补全 ./ 及各级父目录项。
// opkg 解包 data.tar.gz 时未启用 extract_create_leading_dirs，不会自动建父目录；
// 缺目录项会导致 /etc/oneshare 等新目录下的文件写入失败。
func withDirs(entries []tarEntry) []tarEntry {
	seen := map[string]bool{}
	out := make([]tarEntry, 0, len(entries)*2)
	addDir := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		out = append(out, tarEntry{name: name, mode: 0755})
	}
	addDir("./")
	for _, e := range entries {
		dir := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(e.name)), "./")
		if dir != "" && dir != "." {
			cur := "./"
			for _, part := range strings.Split(dir, "/") {
				cur += part + "/"
				addDir(cur)
			}
		}
		out = append(out, e)
	}
	return out
}

func buildTarGz(entries []tarEntry) []byte {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	now := time.Now().Truncate(time.Second)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:    e.name,
			Mode:    e.mode,
			ModTime: now,
			Format:  tar.FormatUSTAR,
		}
		if e.isDir() {
			hdr.Typeflag = tar.TypeDir
		} else {
			hdr.Typeflag = tar.TypeReg
			hdr.Size = int64(len(e.data))
		}
		_ = tw.WriteHeader(hdr)
		if !e.isDir() {
			_, _ = tw.Write(e.data)
		}
	}
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "ipk-build: "+format+"\n", a...)
	os.Exit(1)
}
