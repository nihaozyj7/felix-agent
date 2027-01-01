package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"felix/acp"
	"felix/agent"
)

/* ================= ACP 内联输入的落盘(复用对话附件能力) =================
 *
 * ACP 的 image 块与 resource(内嵌文本)块带的是内容字节/文本,而 Felix 的附件模型
 * 只认本地路径:落盘到该对话的附件目录 %AppData%\Felix\attachments\<对话id>\
 * (与剪贴板粘贴图片同一位置、同一套去重命名),之后交给 req.Images / req.Files,
 * 由 attachAttachmentPrefix 拼成与 GUI 完全一致的附件路径清单 —— 模型照旧用
 * view_image / read 自己看,不把 base64 直发 vision。
 *
 * 限制:图片张数/单张大小与 GUI 附件同口径(agent.MaxAttachedImages / maxImageBytes);
 * 内嵌文本资源的个数与体积上限在协议层定义(acp.MaxPrompt*),这里再兜一层。
 */

// saveACPImages 把内联图片字节写到对话附件目录,返回可放进 req.Images 的引用。
func saveACPImages(convId string, images []acp.PromptImage) ([]agent.ImageInput, error) {
	if len(images) == 0 {
		return nil, nil
	}
	if len(images) > agent.MaxAttachedImages {
		return nil, fmt.Errorf("一条消息最多附带 %d 张图片", agent.MaxAttachedImages)
	}
	dir, err := attachmentDir(convId)
	if err != nil {
		return nil, fmt.Errorf("无法创建附件目录: %w", err)
	}
	out := make([]agent.ImageInput, 0, len(images))
	for i, img := range images {
		if len(img.Data) == 0 {
			return nil, fmt.Errorf("第 %d 张图片内容为空", i+1)
		}
		if len(img.Data) > maxImageBytes {
			return nil, fmt.Errorf("第 %d 张图片超过 %dMB 上限", i+1, maxImageBytes>>20)
		}
		name := fmt.Sprintf("acp-image-%d%s", i+1, imageExtForMime(img.MimeType))
		dst := uniqueFilePath(dir, sanitizeFileName(name))
		if err := os.WriteFile(dst, img.Data, 0o644); err != nil {
			return nil, fmt.Errorf("写入图片附件失败: %w", err)
		}
		out = append(out, agent.ImageInput{Path: dst, Name: filepath.Base(dst)})
	}
	return out, nil
}

// saveACPResources 把内嵌文本资源写成对话附件目录下的文本文件,返回可放进 req.Files 的引用。
func saveACPResources(convId string, resources []acp.PromptResource) ([]agent.FileInput, error) {
	if len(resources) == 0 {
		return nil, nil
	}
	if len(resources) > acp.MaxPromptResources {
		return nil, fmt.Errorf("内嵌文本资源最多 %d 个", acp.MaxPromptResources)
	}
	total := 0
	for i, r := range resources {
		if len(r.Text) > acp.MaxPromptResourceBytes {
			return nil, fmt.Errorf("第 %d 个内嵌文本资源超过 %dKB 上限", i+1, acp.MaxPromptResourceBytes>>10)
		}
		total += len(r.Text)
		if total > acp.MaxPromptResourceTotal {
			return nil, fmt.Errorf("内嵌文本资源总量超过 %dKB 上限", acp.MaxPromptResourceTotal>>10)
		}
	}
	dir, err := attachmentDir(convId)
	if err != nil {
		return nil, fmt.Errorf("无法创建附件目录: %w", err)
	}
	out := make([]agent.FileInput, 0, len(resources))
	for _, r := range resources {
		if strings.TrimSpace(r.Text) == "" {
			continue
		}
		dst := uniqueFilePath(dir, sanitizeFileName(acpResourceFileName(r.URI, r.MimeType)))
		if err := os.WriteFile(dst, []byte(r.Text), 0o644); err != nil {
			return nil, fmt.Errorf("写入内嵌文本附件失败: %w", err)
		}
		out = append(out, agent.FileInput{Path: dst, Name: filepath.Base(dst)})
	}
	return out, nil
}

// acpResourceFileName 由内嵌资源的 uri / mimeType 推出附件文件名。
// uri 可能不是文件路径(untitled:… 之类),所以先尽量还原本地路径,取不到再清洗成安全名。
func acpResourceFileName(uri, mimeType string) string {
	p := fileURIPath(strings.TrimSpace(uri))
	if p == "" {
		p = strings.TrimSpace(uri)
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	base := filepath.Base(p)
	if base == "." || base == "/" || strings.TrimSpace(base) == "" {
		base = "内嵌文本"
	}
	base = sanitizeFileName(base)
	if filepath.Ext(base) == "" {
		base += acpTextFileExt(mimeType)
	}
	return base
}

// acpTextFileExt 按内嵌文本资源的 mimeType 给个扩展名(未知一律 .txt):
// 模型按路径判断文件类型,没有扩展名会让它多花一轮去猜。
func acpTextFileExt(mimeType string) string {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if i := strings.Index(m, ";"); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	switch m {
	case "text/markdown", "text/x-markdown":
		return ".md"
	case "application/json":
		return ".json"
	case "application/xml", "text/xml":
		return ".xml"
	case "text/html":
		return ".html"
	case "text/css":
		return ".css"
	case "text/javascript", "application/javascript":
		return ".js"
	case "text/x-go", "application/x-go":
		return ".go"
	default:
		return ".txt"
	}
}
