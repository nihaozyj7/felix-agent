package main

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"felix/agent"
)

/* ================= 图片附件:读取与发送前预处理 =================
 *
 * 用户在输入区附加图片(统一走 attachpick.go 的 PickAttachments),文件被复制进对话
 * 附件目录,内容转 data URI 只用于前端预览;发送时按「只发路径」处理:把本地路径以
 * 文本插入消息,由模型自行决定是否调用 view_image(理由见 attach_images.go 顶部)。
 */

// maxImageBytes 单张图片大小上限(约 20MB),超过则拒绝,避免白复制一个读不动的大文件。
const maxImageBytes = 20 << 20

// imageExtensions 文件选择框允许的图片扩展名。
const imageExtensions = "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp"

// PickedImage 一次图片选择的结果(路径 + 预览 data URI)。
type PickedImage struct {
	Path    string `json:"path"`    // 本地绝对路径(发送时宿主据此读文件)
	Name    string `json:"name"`    // 文件名(展示用)
	DataURI string `json:"dataUri"` // 预览用 data URI(读文件转 base64)
	Error   string `json:"error"`   // 该文件读取失败原因(空 = 成功)
}

// imageDataURI 读取图片文件并转为 data URI(base64);超过上限或不可读时返回错误。
func imageDataURI(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("无法读取文件:%v", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("不是文件")
	}
	if info.Size() > maxImageBytes {
		return "", fmt.Errorf("图片超过 20MB 上限")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取失败:%v", err)
	}
	mt := imageMimeType(path, data)
	return "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// imageMimeType 按扩展名(优先)或内容嗅探返回图片 MIME 类型。
func imageMimeType(path string, data []byte) string {
	if mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); mt != "" {
		return mt
	}
	return http.DetectContentType(data)
}

/* ---------------- 图片发送预处理 ---------------- */

// withImageLinks 把图片路径列表拼进 prompt。说明句式来自可编辑片段 prompts/image_attach.md。
//
// 路径在添加附件时就已复制进对话附件目录(见 attachments.go),这里只做存在性检查:
// 文件缺失时如实注明,免得模型对着一个不存在的路径反复调用 view_image。
func withImageLinks(prompt string, images []agent.ImageInput) string {
	var lines strings.Builder
	for _, img := range images {
		if _, err := os.Stat(img.Path); err != nil {
			fmt.Fprintf(&lines, "- %s(文件已不存在,无法读取)\n", img.Path)
			continue
		}
		fmt.Fprintf(&lines, "- %s\n", img.Path)
	}
	note := promptText("image_attach", map[string]any{"Images": strings.TrimRight(lines.String(), "\n")})
	var sb strings.Builder
	sb.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		sb.WriteString("\n\n")
	}
	sb.WriteString(note)
	sb.WriteString("\n")
	return sb.String()
}
