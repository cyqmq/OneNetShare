//go:build windows

package esurfing

import (
	"encoding/base64"
	"fmt"
	"syscall"
	"unsafe"
)

// DPAPI 解密（Windows，当前用户作用域）：与 C# 侧
// ProtectedData.Unprotect(..., DataProtectionScope.CurrentUser) 对应。
//
// CryptUnprotectData 的 DATA_BLOB 约定：输入密文为 UTF-8 字节，输出解密后
// 明文同样为 UTF-8 字节（C# 侧对 UTF-8 编码的密码做 Protect）。
var (
	crypt32           = syscall.NewLazyDLL("crypt32.dll")
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree     = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func decryptDPAPI(encoded string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("base64: %w", err)
	}
	if len(raw) == 0 {
		return "", fmt.Errorf("empty dpapi blob")
	}

	var in dataBlob
	in.cbData = uint32(len(raw))
	in.pbData = &raw[0]

	var out dataBlob
	r1, _, e1 := procUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0, 0, 0,
		0,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("CryptUnprotectData: %v", e1)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))

	buf := unsafe.Slice(out.pbData, int(out.cbData))
	return string(buf), nil
}
