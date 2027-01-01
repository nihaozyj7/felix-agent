package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ---------------- 附件:工作区内文件的另存与读取 ---------------- */

// SaveAttachment 把展示附件保存到用户选择的位置(弹出保存对话框,复制文件)。
// 仅允许保存当前对话工作区内的文件(工作区所有权)。
func (a *App) SaveAttachment(convId, srcPath string) string {
	/* 只读/导出路径:工作区未登记就当作不可用,绝不在这里懒创建(否则会把
	 * 新对话的工作区登记成临时目录,见 workspaceIfRegistered) */
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return ""
	}
	src, err := filepath.Abs(srcPath)
	if err != nil {
		return ""
	}
	if !pathInWorkspace(ws, src) {
		return "" // 拒绝工作区外的附件另存
	}
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return ""
	}
	dst, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "保存附件",
		DefaultFilename: filepath.Base(src),
	})
	if err != nil || dst == "" {
		return "" // 用户取消
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return ""
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return ""
	}
	return dst
}

// SaveAttachmentResult 附件保存结果
type SaveAttachmentResult struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// SaveBatchFolder 把一批展示附件(同一 show_files 调用的文件)整体另存为一个文件夹。
// 弹出目录选择框,在所选目录下创建 group 子目录(有分组名时)并复制全部文件;
// 仅允许保存当前对话工作区内的文件。
func (a *App) SaveBatchFolder(convId, group string, paths []string) SaveAttachmentResult {
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return SaveAttachmentResult{Error: "工作区不可用"}
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择保存位置(将新建文件夹存放全部文件)",
	})
	if err != nil || dir == "" {
		return SaveAttachmentResult{Error: "已取消"}
	}
	target := dir
	if strings.TrimSpace(group) != "" {
		target = filepath.Join(dir, sanitizeFolderName(group))
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return SaveAttachmentResult{Error: "创建文件夹失败:" + err.Error()}
	}
	saved := 0
	for _, p := range paths {
		src, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if !pathInWorkspace(ws, src) {
			continue // 工作区外的文件不复制
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(target, filepath.Base(src)), data, 0o644); err != nil {
			continue
		}
		saved++
	}
	if saved == 0 {
		return SaveAttachmentResult{Error: "没有可保存的文件"}
	}
	return SaveAttachmentResult{Path: target}
}

// sanitizeFolderName 清洗分组名,去除文件系统非法字符,防止路径注入
func sanitizeFolderName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "files"
	}
	var sb strings.Builder
	for _, r := range name {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			sb.WriteRune('_')
		default:
			sb.WriteRune(r)
		}
	}
	out := strings.Trim(sb.String(), " .")
	if out == "" {
		return "files"
	}
	return out
}

// ReadAttachmentResult 附件读取结果(HTML 预览等用)
type ReadAttachmentResult struct {
	Content string `json:"content"`
	Error   string `json:"error"`
}

// ReadAttachment 读取对话工作区内附件的内容(用于 HTML 附件预览)。
// 与 SaveAttachment 同样受工作区所有权约束;普通附件上限 2MB,HTML 上限 12MB。
func (a *App) ReadAttachment(convId, srcPath string) ReadAttachmentResult {
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return ReadAttachmentResult{Error: "工作区不可用"}
	}
	src, err := filepath.Abs(srcPath)
	if err != nil {
		return ReadAttachmentResult{Error: err.Error()}
	}
	if !pathInWorkspace(ws, src) {
		return ReadAttachmentResult{Error: "拒绝访问工作区外文件"}
	}
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return ReadAttachmentResult{Error: "文件不可读"}
	}
	if limit := previewLimit(src, 2<<20); info.Size() > limit {
		return ReadAttachmentResult{Error: fmt.Sprintf("文件过大(超过 %dMB),无法预览", limit>>20)}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return ReadAttachmentResult{Error: err.Error()}
	}
	return ReadAttachmentResult{Content: string(data)}
}
