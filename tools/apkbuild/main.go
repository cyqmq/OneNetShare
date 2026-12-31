// apkbuild 打包 OneNetShare 为 OpenWrt 25.12+ 的 .apk（APKv3 / ADB 格式）。
// 使用 apk-tools v3 的纯 Go 复刻实现（github.com/M0Rf30/pkgformat/apk/adb，
// 其 ADB 块与官方 apk mkpkg 逐字节一致），无需 Linux/Docker/SDK。
//
// 用法（任意目录）：
//
//	go -C tools/apkbuild run . -bin ../../proxy/build/hotspot-proxy-linux-arm64 \
//	    -n1 ../../openwrt/n1 -arch aarch64_cortex-a53 -version 1.0.0-r0
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/M0Rf30/pkgformat/apk/adb"
)

func main() {
	bin := flag.String("bin", "../../proxy/build/hotspot-proxy-linux-arm64", "arm64 二进制路径")
	n1 := flag.String("n1", "../../openwrt/n1", "N1 配置目录（config.json/oneshare.init/*.nft/luci25/脚本）")
	arch := flag.String("arch", "aarch64_cortex-a53", "OpenWrt 架构（cat /etc/apk/arch 查看）")
	version := flag.String("version", "1.0.0-r0", "apk 版本（apk 用 X.Y.Z-rN）")
	out := flag.String("out", "", "输出 apk 路径（空=自动命名）")
	flag.Parse()

	if *out == "" {
		*out = filepath.Join(*n1, fmt.Sprintf("oneshare-proxy-%s.apk", *version))
	}

	read := func(rel string) []byte {
		p := filepath.Join(*n1, filepath.FromSlash(rel))
		data, err := os.ReadFile(p)
		if err != nil {
			fatal("read %s: %v", p, err)
		}
		return data
	}
	readAbs := func(p string) []byte {
		data, err := os.ReadFile(p)
		if err != nil {
			fatal("read %s: %v", p, err)
		}
		return data
	}

	files := []adb.File{
		adb.MemFile("usr/bin/oneshare-proxy", 0o755, readAbs(*bin)),
		adb.MemFile("etc/init.d/oneshare", 0o755, read("oneshare.init")),
		adb.MemFile("etc/oneshare/config.json", 0o644, read("config.json")),
		adb.MemFile("etc/nftables.d/oneshare-redirect.nft", 0o644, read("redirect.nft")),
		adb.MemFile("etc/nftables.d/oneshare-ttl.nft", 0o644, read("ttl.nft")),
		adb.MemFile("etc/nftables.d/oneshare-quic2tcp.nft", 0o644, read("quic2tcp.nft")),
		adb.MemFile("www/luci-static/resources/view/oneshare.js", 0o644, read("luci25/view/oneshare.js")),
		adb.MemFile("usr/share/luci/menu.d/luci-app-oneshare.json", 0o644, read("luci25/menu.d/luci-app-oneshare.json")),
		adb.MemFile("usr/share/rpcd/acl.d/luci-app-oneshare.json", 0o644, read("luci25/acl.d/luci-app-oneshare.json")),
	}

	spec := &adb.Spec{
		Info: adb.Info{
			Name:        "oneshare-proxy",
			Version:     *version,
			Arch:        *arch,
			Description: "OneNetShare transparent proxy + anti-detect (TTL/UA/QUIC) with LuCI page",
			License:     "MIT",
			Origin:      "OneNetShare",
			Maintainer:  "OneNetShare",
			URL:         "https://github.com/cyqmq/OneNetShare",
			Depends:     []string{"libc"},
		},
		Scripts: adb.Scripts{
			PostInstall:   string(read("postinst")),
			PreDeinstall:  string(read("prerm")),
			PostDeinstall: string(read("postrm")),
			PreUpgrade:    string(read("preupgrade")),
			PostUpgrade:   string(read("postupgrade")),
		},
		Files: files,
	}

	f, err := os.Create(*out)
	if err != nil {
		fatal("create %s: %v", *out, err)
	}
	pkg, werr := adb.WritePackage(f, spec, adb.WriteOptions{})
	cerr := f.Close()
	if werr != nil {
		os.Remove(*out)
		fatal("write apk: %v", werr)
	}
	if cerr != nil {
		fatal("close apk: %v", cerr)
	}

	// 回读校验（结构解码 + 文件数 + 脚本）
	rf, err := os.Open(*out)
	if err != nil {
		fatal("reopen: %v", err)
	}
	back, perr := adb.ParsePackage(rf, adb.ReadOptions{})
	rf.Close()
	if perr != nil {
		fatal("verify parse: %v", perr)
	}

	st, _ := os.Stat(*out)
	fmt.Printf("OK apk = %s (%d bytes)\n", *out, st.Size())
	fmt.Printf("  name=%s version=%s arch=%s files=%d installed_size=%d\n",
		back.Info.Name, back.Info.Version, back.Info.Arch, len(pkg.Paths), back.Info.InstalledSize)
	fmt.Printf("  scripts: post-install=%v pre-deinstall=%v post-deinstall=%v pre-upgrade=%v post-upgrade=%v\n",
		back.Scripts.PostInstall != "", back.Scripts.PreDeinstall != "", back.Scripts.PostDeinstall != "",
		back.Scripts.PreUpgrade != "", back.Scripts.PostUpgrade != "")
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "apkbuild: "+format+"\n", a...)
	os.Exit(1)
}
