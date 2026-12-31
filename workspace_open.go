package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ---------------- 打开:资源管理器、选择目录、打开文件夹建新对话 ---------------- */

// OpenWorkspaceInExplorer 在系统资源管理器中打开对话工作区(状态栏点击触发)
func (a *App) OpenWorkspaceInExplorer(convId string) string {
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return ""
	}
	// 启动不等待,避免阻塞 UI;跨平台分支与隐藏标志统一由 openDirWithSystem 处理
	openDirWithSystem(ws)
	return ws
}

// OpenDirInExplorer 在系统资源管理器中打开指定目录(设置界面点击技能目录路径等)。
// 目录不存在时返回 false:绝不把不存在的路径交给 explorer(会弹出
// 「Windows 找不到 'xxx' 文件」对话框,见 openpath.go OpenExternal 的说明)。
func (a *App) OpenDirInExplorer(path string) bool {
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return false
	}
	openDirWithSystem(path)
	return true
}

// WorkspaceOpenResult 打开文件夹创建新对话的返回
type WorkspaceOpenResult struct {
	ConvId string `json:"convId"`
	Path   string `json:"path"`
	Error  string `json:"error"`
}

// SelectDirectory 仅弹出文件夹选择框并返回路径(设置界面添加技能目录等用,不产生对话)
func (a *App) SelectDirectory() string {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择文件夹",
	})
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

// OpenWorkspaceFolder 弹出文件夹选择框;用户选择后创建一个新对话,
// 并把所选文件夹设为新对话的工作区(返回新对话 id 与路径)。
func (a *App) OpenWorkspaceFolder() WorkspaceOpenResult {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择文件夹作为新对话的工作区",
	})
	if err != nil {
		return WorkspaceOpenResult{Error: "选择文件夹失败:" + err.Error()}
	}
	if dir == "" {
		return WorkspaceOpenResult{Error: "已取消"} // 用户取消,非错误,前端据此不动作
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return WorkspaceOpenResult{Error: err.Error()}
	}
	convId := fmt.Sprintf("ws-%d", time.Now().UnixNano())
	_ = idx.set(convId, abs)
	return WorkspaceOpenResult{ConvId: convId, Path: abs}
}
