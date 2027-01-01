package main

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 工具读过的文件:气泡里的「查看」入口 =================
 *
 * read / view_image 的参数路径是**相对对话工作区**的(见 resolveInWorkspace),
 * 前端拿到那句原始参数后没法自己打开文件:它不知道工作区在哪,也不该去猜。
 * 所以由宿主解析路径 + 判定类型,一次回传前端能直接渲染的形态:
 *   - kind=text  → 内容(读到 1MB 为止(HTML 12MB),超出标记 Truncated)
 *   - kind=image → 本地图片 URL(长边 ≤ imagePreviewMaxSide,见 localimage.go;不用 data URI)
 *   - kind=other → 只回解析后的绝对路径,前端改用系统默认程序打开
 *
 * 图片判定一律以文件头魔数为准(扩展名不可信,见 sniffImageMime)。
 */

// ToolFilePreview 工具文件预览结果(kind: text / image / other;失败时 Error 非空)
type ToolFilePreview struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`    // 解析出来的绝对路径(前端据此「打开所在位置」/默认程序打开)
	Title     string `json:"title"`   // 文件名
	Content   string `json:"content"` // kind=text:正文
	Truncated bool   `json:"truncated"`
	URL       string `json:"url"` // kind=image:可直接放进 <img src> 的本地图片 URL(见 localimage.go)
	Error     string `json:"error"`
}

const (
	// imagePreviewMaxSide 查看大图时的长边上限(气泡缩略图另见 message_image.go 的 320)。
	// 1200 在 2x 屏上仍看得清细节,base64 一般压在数百 KB 量级。
	imagePreviewMaxSide = 1200
	// imagePreviewQuality 查看大图时 JPEG 编码质量(有透明通道时仍走 PNG)。
	imagePreviewQuality = 88
	// filePreviewTextMax 进文本预览的文件体积上限(内容另按 textPreviewMax 截断):
	// 比 1MB 放宽到 8MB,让 read 过的日志/大文件也能先看个开头。
	filePreviewTextMax = 8 << 20
)

// PreviewConversationFile 把工具参数里的路径解析成绝对路径并读成前端可预览的形态。
// 只读:不登记、不创建工作区(未登记时相对路径直接报错)。
func (a *App) PreviewConversationFile(convId, path string) ToolFilePreview {
	full, err := previewFilePath(convId, path)
	if err != nil {
		return ToolFilePreview{Error: err.Error()}
	}
	info, err := os.Stat(full)
	if err != nil {
		return ToolFilePreview{Path: full, Error: "文件不存在:" + full}
	}
	if info.IsDir() {
		return ToolFilePreview{Path: full, Error: "这是目录,不是文件"}
	}
	r := ToolFilePreview{Path: full, Title: filepath.Base(full)}

	// 图片:魔数认得出就走图片预览(体积超限等失败时降级成 other,由前端用默认程序打开)
	if sniffFileImageMime(full) != "" {
		if u := localImages.url(full, imagePreviewMaxSide, imagePreviewQuality); u != "" {
			r.Kind = "image"
			r.URL = u
			return r
		}
		r.Kind = "other"
		return r
	}
	// 文本:与气泡路径预览同一口径(文件头 512 字节无 NUL),只读到 1MB 为止(HTML 12MB)
	if isTextFileOnDisk(full, info.Size()) {
		f, oerr := os.Open(full)
		if oerr != nil {
			return ToolFilePreview{Path: full, Error: oerr.Error()}
		}
		defer f.Close()
		buf := make([]byte, min(info.Size(), previewLimit(full, textPreviewMax)))
		n, _ := io.ReadFull(f, buf)
		r.Kind = "text"
		r.Content = decodeOutput(buf[:n]) // 复用命令输出的 GBK→UTF-8 容错
		r.Truncated = info.Size() > int64(n)
		return r
	}
	// 其余(二进制、超大文本):不在程序内预览,交给系统默认程序
	r.Kind = "other"
	return r
}

// ImagePreviewURL 给一张大图的本地图片 URL(长边 ≤ imagePreviewMaxSide),供查看层展示。
// 读不到/不是图片/体积超限时返回空串,前端据此提示改用系统默认程序打开。
func (a *App) ImagePreviewURL(path string) string {
	return localImages.url(strings.Trim(strings.TrimSpace(path), `"`), imagePreviewMaxSide, imagePreviewQuality)
}

// ConversationImageURL 把正文里写的本地图片路径(相对对话工作区或绝对路径)解析并登记
// 成可直接显示的 URL。不是图片、读不到或路径解析失败时返回空串。
// 只读:不登记、不创建工作区(未登记时相对路径直接失败)。
func (a *App) ConversationImageURL(convId, path string) string {
	return a.ConversationImageView(convId, path).URL
}

// ConversationImageView 同 ConversationImageURL,另带出图后的像素尺寸。
// 前端拿宽度/高度先把版面占住,图片字节到了不再改变消息高度(会高度抖动与虚拟滚动重算)。
func (a *App) ConversationImageView(convId, path string) localImageView {
	full, err := previewFilePath(convId, path)
	if err != nil {
		return localImageView{}
	}
	if sniffFileImageMime(full) == "" {
		return localImageView{}
	}
	return localImages.view(full, imagePreviewMaxSide, imagePreviewQuality)
}

// previewFilePath 把工具参数里的路径解析成绝对路径:绝对路径原样 clean,
// 相对路径按对话工作区解析(未登记时报错,不做懒创建)。
// 正文 Markdown 渲染会把路径里的非 ASCII 做 percent 编码(中文目录/文件名 → %E6%88%AA…),
// 前端传进来的可能就是编码后的样子:原样找不到文件时再 URL 解码试一次,仍找不到回原样路径(报错口径不变)。
func previewFilePath(convId, raw string) (string, error) {
	p := strings.Trim(strings.TrimSpace(raw), `"`)
	if p == "" {
		return "", errors.New("路径为空")
	}
	full, err := previewResolve(convId, p)
	if err != nil {
		return "", err
	}
	if _, sErr := os.Stat(full); sErr == nil {
		return full, nil
	}
	if unescaped, uErr := url.PathUnescape(p); uErr == nil && unescaped != p {
		if alt, aErr := previewResolve(convId, unescaped); aErr == nil {
			if _, sErr := os.Stat(alt); sErr == nil {
				return alt, nil
			}
		}
	}
	return full, nil
}

// previewResolve 把路径按绝对/相对工作区两种口径解析成绝对路径,不查存在性。
func previewResolve(convId, p string) (string, error) {
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return "", errors.New("找不到该对话的工作区,无法定位相对路径:" + p)
	}
	return filepath.Join(ws, filepath.FromSlash(p)), nil
}

// sniffFileImageMime 读文件头判定图片格式(认不出返回空串,见 sniffImageMime)。
func sniffFileImageMime(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	return sniffImageMime(head[:n])
}

// isTextFileOnDisk 判断文件是否可按文本预览:不超过对应预览上限 且文件头
// 512 字节不含 NUL(UTF-16/二进制含 NUL),与 InspectPath 的文本口径一致。
func isTextFileOnDisk(path string, size int64) bool {
	if size > previewLimit(path, filePreviewTextMax) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return bytes.IndexByte(head[:n], 0) < 0
}
