package main

import (
	"bytes"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
)

/* ================= 图片附件:类型判定 =================
 *
 * 用户在输入区附加图片(统一走 attachpick.go 的 PickAttachments),只记录**原绝对路径**,
 * 不复制文件、不预读内容:发送时把路径以文本插入消息,由模型自行决定是否调用
 * view_image(理由见 attach_images.go 顶部)。
 *
 * 前端画缩略图也不再要整份 base64,改成按路径调 App.ImageThumb 出 ≤320px 的小图
 * (见 message_image.go),所以这里不再有「读整个文件转 data URI」的函数。
 */

// maxImageBytes 单张图片大小上限(约 20MB),超过则降级为普通文件附件,避免模型
// 拿到一个读不动的大文件后反复调用 view_image 失败。
const maxImageBytes = 20 << 20

// imageExtensions 文件选择框允许的图片扩展名。
const imageExtensions = "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp"

// PickedImage 一次图片选择的结果(路径 + 可选预览 data URI)。
type PickedImage struct {
	Path    string `json:"path"`    // 本地绝对路径(发送时宿主据此读文件)
	Name    string `json:"name"`    // 文件名(展示用)
	DataURI string `json:"dataUri"` // 已不再回传(前端按路径取缩略图),保留字段兼容历史绑定
	Error   string `json:"error"`   // 该文件读取失败原因(空 = 成功)
}

// sniffImageMime 按文件头魔数判定图片格式,认不出返回空串。
//
// 只看扩展名是不够的:PowerShell 5.1 用 `>` 重定向写出的文件会带 UTF-16 BOM,
// `adb exec-out screencap -p > x.png` 得到的就是「FF FE + UTF-16 文本」：扩展名
// 是 .png、内容根本不是图片,送进视觉通道会被上游直接 400。
func sniffImageMime(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	case bytes.HasPrefix(data, []byte("BM")):
		return "image/bmp"
	}
	return ""
}

// imageMimeType 返回图片 MIME 类型:以文件头魔数为准(扩展名不可信,见 sniffImageMime),
// 魔数认不出时才回退扩展名,再不行才做内容嗅探。
func imageMimeType(path string, data []byte) string {
	if mt := sniffImageMime(data); mt != "" {
		return mt
	}
	if mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); mt != "" {
		return mt
	}
	return http.DetectContentType(data)
}
