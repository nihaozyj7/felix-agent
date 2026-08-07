//go:build windows

package main

import (
	"encoding/base64"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

/* ================= API 密钥加密存储(Windows DPAPI) =================
 *
 * settings.json 中的 apiKey 不再明文落盘:保存前用 DPAPI
 * (CryptProtectData,绑定当前 Windows 用户)加密后以
 * "enc:v1:<base64>" 形式写入。即使 settings.json 被 read_file
 * 等途径读到,拿到的也只是密文,无法还原。解密仅在内存中进行。
 */

const secretPrefix = "enc:v1:"

func dpapiEncrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	data := []byte(plain)
	if len(data) == 0 {
		return "", nil
	}
	in := windows.DataBlob{
		Size: uint32(len(data)),
		Data: (*byte)(unsafe.Pointer(&data[0])),
	}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, 0, &out); err != nil {
		return "", fmt.Errorf("DPAPI 加密失败: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return base64.StdEncoding.EncodeToString(unsafe.Slice(out.Data, out.Size)), nil
}

func dpapiDecrypt(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", fmt.Errorf("DPAPI 密文解码失败: %w", err)
	}
	if len(data) == 0 {
		return "", nil
	}
	in := windows.DataBlob{
		Size: uint32(len(data)),
		Data: (*byte)(unsafe.Pointer(&data[0])),
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, 0, &out); err != nil {
		return "", fmt.Errorf("DPAPI 解密失败: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return string(unsafe.Slice(out.Data, out.Size)), nil
}
