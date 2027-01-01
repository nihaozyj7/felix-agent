package main

import (
	"bytes"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
)

/* ================= 图片附件:类型判定 =================
 *
 * 用户在输入区附加图片(统一走 attachpick.go 的 PickAttachments),只记录**原绝对路径**,
 * 不复制文件、不预读内容:发送时把路径以文本插入消息(attach_prefix.go),由模型自行决定
 * 是否调用 view_image。
 *
 * 前端画缩略图也不再要整份 base64,改成按路径调 App.ImageThumbURL 取 ≤320px 的小图
 * (见 message_image.go),所以这里不再有「读整个文件转 data URI」的函数。
 */

// maxImageBytes 单张图片大小上限(约 20MB),超过则降级为普通文件附件,避免模型
// 拿到一个读不动的大文件后反复调用 view_image 失败。
const maxImageBytes = 20 << 20

// maxImagePixels 单张图片的像素总数上限(约 1 亿像素,可覆盖手机亿像素照片与 8K 屏摄)。
//
// 为什么必须有这一道门:标准库解码器按**文件头里声明的尺寸**直接分配内存
// (image/png 读完 IHDR 就 image.NewRGBA(w×h)、image/gif 按帧描述符 NewPaletted),
// 所以几百字节、IHDR 写着 65535×65535 的「PNG」足以让进程尝试分配十几 GB →
// `fatal error: runtime: out of memory`,整进程退出(recover 兜不住,不是 panic)。
// 字节数上限(maxImageBytes)拦不住这种文件,必须在 image.Decode 之前用
// DecodeConfig 判一次像素总数(见 checkImagePixels)。
//
// 超限一律报错,不做自动缩放/压缩:让工具失败得可见,由用户自己缩小后再来。
const maxImagePixels = 100 << 20

// checkImagePixels 在真正解码之前按 image.DecodeConfig 给出的宽高判定像素总数。
// 所有解码点(OCR、view_image 的 GIF/网格分支、气泡缩略图)都必须在 Decode 前调它。
func checkImagePixels(w, h int) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("图片尺寸无效")
	}
	if px := int64(w) * int64(h); px > maxImagePixels {
		return fmt.Errorf("图片尺寸 %d×%d(约 %d 百万像素)超过 %d 百万像素上限,请先缩小图片后再试",
			w, h, px/1_000_000, maxImagePixels/1_000_000)
	}
	return nil
}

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
