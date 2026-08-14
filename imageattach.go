package main

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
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
