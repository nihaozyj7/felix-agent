package main

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/agent"
)

/* ================= 图片附件:选择与读取 =================
 *
 * 用户在输入区附加图片:通过系统文件选择框多选图片,读取内容转 data URI
 * 供前端预览;发送时再由宿主按「当前模型是否支持图片输入」决定:
 *   - 支持 → 直发 vision content(base64 data URI)
 *   - 不支持 → 复制到临时目录,生成本地文件路径以文本插入消息
 */

// maxImageBytes 单张图片大小上限(约 20MB),超过则拒绝,避免 base64 后请求体过大。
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

// PickImages 弹出文件选择框(多选图片),读取文件并返回路径与预览 data URI。
// 用户取消或读取全部失败时返回空列表;浏览器预览模式(无 runtime 上下文)返回 nil。
func (a *App) PickImages() []PickedImage {
	if a.ctx == nil {
		return nil
	}
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择图片",
		Filters: []runtime.FileFilter{{
			DisplayName: "图片文件",
			Pattern:     imageExtensions,
		}},
	})
	if err != nil || len(paths) == 0 {
		return nil // 用户取消或选择失败
	}
	out := make([]PickedImage, 0, len(paths))
	for _, p := range paths {
		pi := PickedImage{Path: p, Name: filepath.Base(p)}
		if uri, err := imageDataURI(p); err != nil {
			pi.Error = err.Error()
		} else {
			pi.DataURI = uri
		}
		out = append(out, pi)
	}
	return out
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

// prepareImages 在进入引擎前预处理本次请求附加的图片:
//   - 模型支持图片输入(VisionModels 含该模型)→ 读取转 data URI 填入 VisionImages;
//   - 不支持(或全部读取失败)→ 复制到临时目录,把本地文件路径以文本拼入 Prompt,
//     供模型自行决定是否调用视觉 MCP 读取。
func (a *App) prepareImages(req *agent.StreamRequest, cfg Settings, model string) {
	if len(req.Images) == 0 {
		return
	}
	if slices.Contains(cfg.VisionModels, model) {
		for _, img := range req.Images {
			if uri, err := imageDataURI(img.Path); err == nil {
				req.VisionImages = append(req.VisionImages, agent.VisionImage{DataURI: uri, Name: img.Name})
			}
		}
		if len(req.VisionImages) > 0 {
			return // 至少一张成功即走 vision 直发
		}
		// 全部失败:降级为链接文本(继续走下方逻辑)
	}
	req.Prompt = withImageLinks(req.ConvId, req.Prompt, req.Images)
}

// withImageLinks 把图片复制到临时目录,返回在原 prompt 后拼接的链接文本。
// 说明句式来自可编辑片段 prompts/image_attach.md(变量 .Images 为路径列表)。
func withImageLinks(convId, prompt string, images []agent.ImageInput) string {
	var lines strings.Builder
	for _, img := range images {
		dst, err := copyImageToTemp(convId, img.Path)
		if err != nil {
			lines.WriteString("- (读取失败:" + err.Error() + ") " + img.Name + "\n")
			continue
		}
		lines.WriteString("- " + dst + "\n")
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

// imageTempDir 返回对话图片临时目录 %AppData%\Felix\temp\<convId>(懒创建)。
func imageTempDir(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "temp", safeConvID(convId))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// copyImageToTemp 把图片复制到对话临时目录(时间戳前缀避免同名覆盖),返回目标路径。
func copyImageToTemp(convId, src string) (string, error) {
	dir, err := imageTempDir(convId)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("%d_%s", time.Now().UnixNano(), filepath.Base(src))
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return "", err
	}
	return dst, nil
}
