//go:build !windows

package main

/* ================= API 密钥加密存储(非 Windows 回退) =================
 * 非 Windows 平台没有 DPAPI,密钥保持明文(与旧行为一致);
 * 该平台由用户自行承担 settings.json 本地泄露风险。
 */

const secretPrefix = "enc:v1:"

func dpapiEncrypt(plain string) (string, error) { return plain, nil }
func dpapiDecrypt(enc string) (string, error)   { return enc, nil }
