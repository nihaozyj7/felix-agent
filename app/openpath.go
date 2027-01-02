package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

/* ================= 气泡内路径/链接点击打开 =================
 *
 * 让气泡输出的路径可点击打开,行为按类型分流(前端先 InspectPath 探测,
 * 再决定走哪条路):
 *   - 目录 → OpenDirInExplorer(资源管理器)
 *   - .exe 等可执行文件 → 前端弹二次确认后 OpenExternal 执行
 *   - 文本文件(普通文本≤1MB,HTML≤12MB 且无 NUL)→ ReadTextPreview 读内容,前端自带预览层展示
 *   - 其他文件 → OpenExternal 用系统默认程序打开
 *   - 网址 → 前端直接用 Wails runtime BrowserOpenURL(见 inline.tsx)
 *
 * 打开行为由用户主动点击触发(非 agent 自动执行),不套工作区约束;
 * 但路径必须真实存在,否则提示错误,不执行任何操作。
 */

const textPreviewMax = 1 << 20 // 普通文本预览上限 1MB

func previewLimit(path string, fallback int64) int64 {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htm":
		return htmlPreviewMax
	}
	return fallback
}

// PathInspect 路径探测结果(前端据此选择打开方式)
type PathInspect struct {
	Exists       bool   `json:"exists"`
	IsDir        bool   `json:"isDir"`
	IsExecutable bool   `json:"isExecutable"`
	IsText       bool   `json:"isText"`
	Size         int64  `json:"size"`
	Error        string `json:"error"`
}

// InspectPath 探测路径:是否存在/目录/可执行/文本。
// 文本判定:大小 普通文本≤1MB,HTML≤12MB 且前 512 字节不含 NUL(UTF-16/二进制含 NUL)。
func (a *App) InspectPath(path string) PathInspect {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if path == "" {
		return PathInspect{Error: "路径为空"}
	}
	info, err := os.Stat(path)
	if err != nil {
		return PathInspect{Error: "文件或目录不存在"}
	}
	r := PathInspect{Exists: true, Size: info.Size()}
	if info.IsDir() {
		r.IsDir = true
		return r
	}
	// Windows 会忽略文件名末尾的点与空格:evil.exe. / evil.exe(尾空格) 实际打开的
	// 仍是 evil.exe。先剥掉尾部点/空格再取扩展名,否则可执行确认会被绕过。
	base := strings.TrimRight(filepath.Base(path), ". ")
	switch strings.ToLower(filepath.Ext(base)) {
	case ".exe", ".com", ".msi", ".bat", ".cmd":
		r.IsExecutable = true
	}
	if info.Size() <= previewLimit(path, textPreviewMax) {
		if f, ferr := os.Open(path); ferr == nil {
			buf := make([]byte, 512)
			n, _ := f.Read(buf)
			f.Close()
			r.IsText = bytes.IndexByte(buf[:n], 0) < 0
		}
	}
	return r
}

// PathsExist 批量探测路径是否存在(交付附件卡片渲染时给已删除的文件打删除线)。
// 只做 os.Stat、不读内容:一批展示附件可能有几十个,逐个走 InspectPath 会连带读文本头。
// 返回值与入参一一对应;空路径/探测失败一律按「不存在」。
func (a *App) PathsExist(paths []string) []bool {
	return pathsExist(paths, false)
}

// WorkspaceDirsExist 排除已删除或被同名文件替代的工作区。
func (a *App) WorkspaceDirsExist(paths []string) []bool {
	return pathsExist(paths, true)
}

func pathsExist(paths []string, dirsOnly bool) []bool {
	out := make([]bool, len(paths))
	for i, p := range paths {
		p = strings.Trim(strings.TrimSpace(p), `"`)
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && (!dirsOnly || info.IsDir()) {
			out[i] = true
		}
	}
	return out
}

// OpenExternal 用系统默认程序打开文件或目录:
// Windows 用 explorer(文件走关联默认程序,目录开资源管理器);其余平台 xdg-open。
func (a *App) OpenExternal(path string) string {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if path == "" {
		return "路径为空"
	}
	// 必须先校验存在性:explorer.exe 拿到坏路径自己不会报错,而是由 shell32 弹出
	// 「Windows 找不到 'xxx' 文件」对话框(路径被截断或只剩分隔符时标题就是个 `\`)。
	// 那个对话框没有任何用处,只有风险。
	if _, err := os.Stat(path); err != nil {
		return "文件或目录不存在:" + path
	}
	if runtime.GOOS == "windows" {
		// explorer.exe 是 GUI 程序,不能设 HideWindow:
		// STARTF_USESHOWWINDOW + SW_HIDE 会被继承,关联程序启动后窗口不可见
		// (与「打开工作区点了没反应」同一个坑,见 openers.go 的 openDirWithSystem)。
		if err := exec.Command("explorer.exe", path).Start(); err != nil {
			return err.Error()
		}
		return ""
	}
	if err := exec.Command("xdg-open", path).Start(); err != nil {
		return err.Error()
	}
	return ""
}

// RevealInExplorer 在系统文件管理器中打开文件所在目录并选中该文件。
// 用于交付卡片上「工作区外文件」的操作:文件本来就在用户磁盘上,
// 再提供「另存为」只会让用户多抄一份,能直接定位到它才是有用的。
// 返回错误文本(空串 = 已启动);path 是目录时等价于打开该目录。
func (a *App) RevealInExplorer(path string) string {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if path == "" {
		return "路径为空"
	}
	info, err := os.Stat(path)
	if err != nil {
		return "文件不存在"
	}
	if info.IsDir() {
		openDirWithSystem(path)
		return ""
	}
	if runtime.GOOS == "windows" {
		// explorer.exe 是 GUI 程序,不能套 hideWindow(窗口会不可见);
		// /select,<path> 让资源管理器定位并选中该文件。
		// 注意 explorer 内部按逗号切这个参数(第 2 段会被当成文件列表索引),
		// 文件名含逗号或引号时无法可靠定位,宁可退化成打开所在目录 ——
		// 定位到错误的位置比不定位糟得多。
		if strings.ContainsAny(path, `,"`) {
			openDirWithSystem(filepath.Dir(path))
			return ""
		}
		if err := exec.Command("explorer.exe", "/select,"+path).Start(); err != nil {
			return err.Error()
		}
		return ""
	}
	openDirWithSystem(filepath.Dir(path))
	return ""
}

// TextPreview 文本预览结果(前端弹出层展示)
type TextPreview struct {
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Error     string `json:"error"`
}

// ReadTextPreview 读取文本文件内容供前端自带预览层展示(普通文本≤1MB,HTML≤12MB,GBK→UTF-8 容错)。
// 超限返回错误(前端可提示改走默认程序打开)。
func (a *App) ReadTextPreview(path string) TextPreview {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return TextPreview{Error: "文件不可读"}
	}
	if limit := previewLimit(path, textPreviewMax); info.Size() > limit {
		return TextPreview{Error: fmt.Sprintf("文件过大(超过 %dMB),请改用默认程序打开", limit>>20)}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return TextPreview{Error: err.Error()}
	}
	content := decodeOutput(data) // 复用命令输出的 GBK→UTF-8 容错
	return TextPreview{Content: content}
}

// ResolveMessagePaths 只返回存在的本地路径，绝不以进程当前目录代替对话工作区。
func (a *App) ResolveMessagePaths(convID string, paths []string) map[string]string {
	out := make(map[string]string)
	root, registered := workspaceIfRegistered(convID)
	for _, raw := range paths {
		p := filepath.FromSlash(raw)
		if p == "" || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
			continue
		}
		if !filepath.IsAbs(p) {
			if !registered || !filepath.IsAbs(root) || filepath.VolumeName(p) != "" || os.IsPathSeparator(p[0]) {
				continue
			}
			p = filepath.Join(root, p)
		}
		p = filepath.Clean(p)
		if info, err := os.Stat(p); err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			out[raw] = p
		}
	}
	return out
}
