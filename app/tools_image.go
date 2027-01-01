package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 图片文件识别:read 的提示转向 =================
 *
 * read 只能返回文本:对图片文件直接转字符串只会得到乱码。模型据此极易误判
 * 「自己无法看图」,因此命中图片时明确告知,而不是把乱码回填给模型。
 */

// imageExtNames 图片扩展名 → 可读类型名。
var imageExtNames = map[string]string{
	".png":  "PNG",
	".jpg":  "JPEG",
	".jpeg": "JPEG",
	".gif":  "GIF",
	".webp": "WebP",
	".bmp":  "BMP",
	".tif":  "TIFF",
	".tiff": "TIFF",
	".ico":  "ICO",
}

// imageFileNotice 判断 path 是否图片文件:是则返回给模型的提示文本,否则返回空串。
// 判定规则:扩展名命中图片白名单,或文件头魔数命中(覆盖无扩展名的截图/导出图)。
func imageFileNotice(path string) string {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return ""
	}
	kind := imageExtNames[strings.ToLower(filepath.Ext(path))]
	if kind == "" {
		kind = sniffImageKind(path)
	}
	if kind == "" {
		return ""
	}
	return fmt.Sprintf("%s 是 %s 图片文件(%.1f KB),read 只能返回文本,无法给出图片内容;需要查看图片请调用 view_image。",
		filepath.Base(path), kind, float64(info.Size())/1024)
}

// sniffImageKind 按文件头魔数判断图片类型(非图片返回空串)。
func sniffImageKind(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := f.Read(head)
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "PNG"
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return "JPEG"
	case bytes.HasPrefix(head, []byte("GIF8")):
		return "GIF"
	case bytes.HasPrefix(head, []byte("BM")):
		return "BMP"
	case len(head) >= 12 && bytes.HasPrefix(head, []byte("RIFF")) && string(head[8:12]) == "WEBP":
		return "WebP"
	}
	return ""
}
