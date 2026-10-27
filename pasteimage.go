package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/* ================= 剪贴板粘贴图片 =================
 *
 * 用户在输入区 Ctrl+V 粘贴截图:WebView 里剪贴板图片只有 Blob/base64,没有本地路径,
 * 而发送侧(agent.ImageInput)需要真实文件路径。这里把 data URI 落盘到
 * %AppData%\Felix\temp\pasted\,再按 PickedImage 返回(与文件选择、拖拽的附件同构)。
 */

// pastedImageDir 返回粘贴图片临时目录(懒创建)。
func pastedImageDir() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "temp", "pasted")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// SavePastedImage 把剪贴板图片(data URI)写成临时文件,返回附件信息。
// 失败时返回的 PickedImage.Error 非空(前端按普通附件错误提示处理)。
func (a *App) SavePastedImage(dataURI, name string) PickedImage {
	out := PickedImage{Name: name}
	data, ext, err := decodeImageDataURI(dataURI)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if len(data) > maxImageBytes {
		out.Error = "图片超过 20MB 上限"
		return out
	}
	dir, err := pastedImageDir()
	if err != nil {
		out.Error = "无法创建临时目录:" + err.Error()
		return out
	}
	base := pastedFileName(name, ext)
	dst := filepath.Join(dir, base)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		out.Error = "写入失败:" + err.Error()
		return out
	}
	out.Path = dst
	out.Name = base
	out.DataURI = dataURI
	return out
}

// decodeImageDataURI 解析 data:image/*;base64,... ,返回字节内容与推荐扩展名。
func decodeImageDataURI(dataURI string) ([]byte, string, error) {
	const prefix = "data:"
	s := strings.TrimSpace(dataURI)
	if !strings.HasPrefix(s, prefix) {
		return nil, "", fmt.Errorf("不是 data URI")
	}
	meta, payload, ok := strings.Cut(s[len(prefix):], ",")
	if !ok {
		return nil, "", fmt.Errorf("data URI 格式不正确")
	}
	mimeType, isBase64 := strings.CutSuffix(meta, ";base64")
	if !isBase64 {
		return nil, "", fmt.Errorf("仅支持 base64 编码的图片")
	}
	if !strings.HasPrefix(mimeType, "image/") {
		return nil, "", fmt.Errorf("不是图片类型:%s", mimeType)
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, "", fmt.Errorf("图片解码失败")
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("图片内容为空")
	}
	return data, imageExtForMime(mimeType), nil
}

// imageExtForMime 按 MIME 类型给出文件扩展名(未知类型按 png 处理)。
func imageExtForMime(mimeType string) string {
	switch strings.ToLower(mimeType) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	default:
		return ".png"
	}
}

// pastedFileName 生成临时文件名:时间戳前缀避免同名覆盖,name 缺失时给默认名。
func pastedFileName(name, ext string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = "粘贴图片" + ext
	} else if filepath.Ext(base) == "" {
		base += ext
	}
	// 去掉可能让路径出问题的字符(剪贴板给的名字不可信)
	base = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '_'
		}
		return r
	}, base)
	return fmt.Sprintf("%d_%s", time.Now().UnixNano(), base)
}
