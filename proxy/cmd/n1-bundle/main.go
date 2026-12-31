// n1-bundle 打包 N1 手动安装包 oneshare-files.tar.gz（USTAR，busybox tar 可解）。
// 适用于 OpenWrt 25.12 / iStoreOS 25.x（apk 版，ipk 不兼容）以及 22.03–24.10（opkg）。
//
// 用法（repo 根）：
//
//	go run ./proxy/cmd/n1-bundle -bin proxy/build/hotspot-proxy-linux-arm64 -out openwrt/n1
package main

import (
	"archive/tar"
	"compress/gzip"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type entry struct {
	dst  string
	src  string
	mode int64
}

func main() {
	bin := flag.String("bin", "proxy/build/hotspot-proxy-linux-arm64", "arm64 二进制路径")
	outDir := flag.String("out", "openwrt/n1", "输出目录（生成 oneshare-files.tar.gz）")
	n1 := flag.String("n1", "openwrt/n1", "N1 配置目录")
	flag.Parse()

	entries := []entry{
		{"usr/bin/oneshare-proxy", *bin, 0755},
		{"etc/init.d/oneshare", filepath.Join(*n1, "oneshare.init"), 0755},
		{"etc/oneshare/config.json", filepath.Join(*n1, "config.json"), 0644},
		{"etc/nftables.d/oneshare-redirect.nft", filepath.Join(*n1, "redirect.nft"), 0644},
		{"etc/nftables.d/oneshare-ttl.nft", filepath.Join(*n1, "ttl.nft"), 0644},
		{"etc/nftables.d/oneshare-quic2tcp.nft", filepath.Join(*n1, "quic2tcp.nft"), 0644},
		{"www/luci-static/resources/view/oneshare.js", filepath.Join(*n1, "luci25", "view", "oneshare.js"), 0644},
		{"usr/share/luci/menu.d/luci-app-oneshare.json", filepath.Join(*n1, "luci25", "menu.d", "luci-app-oneshare.json"), 0644},
		{"usr/share/rpcd/acl.d/luci-app-oneshare.json", filepath.Join(*n1, "luci25", "acl.d", "luci-app-oneshare.json"), 0644},
	}

	out := filepath.Join(*outDir, "oneshare-files.tar.gz")
	f, err := os.Create(out)
	if err != nil {
		fatal("create: %v", err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	now := time.Now()

	for _, e := range entries {
		data, rerr := os.ReadFile(e.src)
		if rerr != nil {
			fatal("read %s: %v", e.src, rerr)
		}
		hdr := &tar.Header{
			Name:     e.dst,
			Mode:     e.mode,
			Size:     int64(len(data)),
			ModTime:  now,
			Typeflag: tar.TypeReg,
			Format:   tar.FormatUSTAR,
		}
		if werr := tw.WriteHeader(hdr); werr != nil {
			fatal("tar header %s: %v", e.dst, werr)
		}
		if _, werr := tw.Write(data); werr != nil {
			fatal("tar write %s: %v", e.dst, werr)
		}
	}
	if err := tw.Close(); err != nil {
		fatal("tar close: %v", err)
	}
	if err := gw.Close(); err != nil {
		fatal("gzip close: %v", err)
	}
	st, _ := os.Stat(out)
	fmt.Printf("OK bundle = %s (%d bytes, %d files)\n", out, st.Size(), len(entries))
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "n1-bundle: "+format+"\n", a...)
	os.Exit(1)
}
