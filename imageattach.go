package main

import (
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

// imageMimeType 按扩展名(优先)或内容嗅探返回图片 MIME 类型。
func imageMimeType(path string, data []byte) string {
	if mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); mt != "" {
		return mt
	}
	return http.DetectContentType(data)
}
