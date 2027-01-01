package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 剪贴板粘贴图片 =================
 *
 * 用户在输入区 Ctrl+V 粘贴截图:WebView 里剪贴板图片只有 Blob/base64,没有本地路径,
 * 而发送侧需要真实文件路径。这里把 data URI 落盘到该对话的附件目录
 * (%AppData%\Felix\attachments\<对话id>\),再按 PickedImage 返回(与文件选择、
 * 拖拽的附件同构)。
 *
 * 为什么不再落 temp\pasted:temp 下的文件会被 SweepTempImages 按 7 天保留期清掉,
 * 而粘贴的截图没有别的副本,一旦被清就彻底丢失(历史消息里的路径指向空文件)。
 * 截图属于对话内容,生命周期应与对话一致 —— 归档在附件目录,删对话时才清理。
 */

// SavePastedImage 把剪贴板图片(data URI)写成该对话的附件文件,返回附件信息。
// 失败时返回的 PickedImage.Error 非空(前端按普通附件错误提示处理)。
func (a *App) SavePastedImage(convId, dataURI, name string) PickedImage {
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
	dir, err := attachmentDir(convId)
	if err != nil {
		out.Error = "无法创建附件目录:" + err.Error()
		return out
	}
	base := pastedFileName(name, ext)
	dst := uniqueFilePath(dir, base)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		out.Error = "写入失败:" + err.Error()
		return out
	}
	out.Path = dst
	out.Name = filepath.Base(dst)
	// 不回传 dataURI:前端缩略图改为按路径调 App.ImageThumbURL 取小图,不必把截图
	// 再 base64 传回前端一次(内容已经落盘,路径就是唯一凭据)。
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

// pastedFileName 生成附件文件名:清洗剪贴板给的名字,name 缺失时给默认名。
// 重名由 uniqueFilePath 追加序号,因此不需要时间戳前缀(看起来就是原始名字)。
func pastedFileName(name, ext string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = "粘贴图片" + ext
	} else if filepath.Ext(base) == "" {
		base += ext
	}
	// 去掉可能让路径出问题的字符(剪贴板给的名字不可信)
	return sanitizeFileName(base)
}
