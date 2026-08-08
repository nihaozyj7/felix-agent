package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

/* ================= 气泡内路径/链接点击打开 =================
 *
 * 让气泡输出的路径可点击打开,行为按类型分流(前端先 InspectPath 探测,
 * 再决定走哪条路):
 *   - 目录 → OpenDirInExplorer(资源管理器)
 *   - .exe 等可执行文件 → 前端弹二次确认后 OpenExternal 执行
 *   - 文本文件(≤1MB 且无 NUL)→ ReadTextPreview 读内容,前端自带预览层展示
 *   - 其他文件 → OpenExternal 用系统默认程序打开
 *   - 网址 → 前端直接用 Wails runtime BrowserOpenURL(见 inline.tsx)
 *
 * 打开行为由用户主动点击触发(非 agent 自动执行),不套工作区约束;
 * 但路径必须真实存在,否则提示错误,不执行任何操作。
 */

const textPreviewMax = 1 << 20 // 文本预览上限 1MB

// PathInspect 路径探测结果(前端据此选择打开方式)
type PathInspect struct {
	Exists       bool   `json:"exists"`
	IsDir        bool   `json:"isDir"`
	IsExecutable bool   `json:"isExecutable"`
	IsText       bool   `json:"isText"`
	Size         int64  `json:"size"`
	Error        string `json:"error"`
	// Resolved 解析后的绝对路径(相对路径/文件名经工作区匹配后返回真实路径;
	// 绝对路径原样返回)。前端点击打开时用它,避免拿原始文本当路径。
	Resolved string `json:"resolved,omitempty"`
}

// InspectPath 探测路径:是否存在/目录/可执行/文本。
// 文本判定:大小 ≤1MB 且前 512 字节不含 NUL(UTF-16/二进制含 NUL)。
func (a *App) InspectPath(path string) PathInspect {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if path == "" {
		return PathInspect{Error: "路径为空"}
	}
	info, err := os.Stat(path)
	if err != nil {
		return PathInspect{Error: "文件或目录不存在"}
	}
	r := PathInspect{Exists: true, Resolved: path, Size: info.Size()}
	if info.IsDir() {
		r.IsDir = true
		return r
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".com", ".msi", ".bat", ".cmd":
		r.IsExecutable = true
	}
	if info.Size() <= textPreviewMax {
		if f, ferr := os.Open(path); ferr == nil {
			buf := make([]byte, 512)
			n, _ := f.Read(buf)
			f.Close()
			r.IsText = bytes.IndexByte(buf[:n], 0) < 0
		}
	}
	return r
}

/* ---------------- 路径候选解析(气泡内路径识别验证) ----------------
 *
 * 前端把文本中"疑似路径"的候选交给 ResolvePath 验证,只有真实存在的才
 * 渲染为可点击链接,避免把 "/可选功能（按需加）" 之类的普通文本当路径:
 *
 *   - 绝对路径(盘符 / UNC / unix 风格 / 反斜杠)→ 直接探测存在性
 *   - ./ 或 ../ 开头 → 在工作区内拼接解析(防逃逸)
 *   - 其他(单文件名 / 相对多段)→ 在工作区内查找匹配(文件名优先精确匹配,
 *     再按目录逐层找同名文件,限深度防大工作区卡顿)
 *
 * 大多数情况下 AI 输出的文件都在当前对话工作区内,故工作区是主要命中源。
 */

// ResolvePath 解析并验证气泡文本中的路径候选;返回 PathInspect(Exists=false 表示
// 不是有效路径,前端不渲染为链接)。Resolved 为解析后的绝对路径,供点击打开。
func (a *App) ResolvePath(convId, candidate string) PathInspect {
	candidate = strings.Trim(strings.TrimSpace(candidate), `"`)
	if candidate == "" {
		return PathInspect{Error: "路径为空"}
	}

	/* 1) 绝对路径:Windows 盘符 / UNC / unix 风格 → 直接探测 */
	if isAbsoluteCandidate(candidate) {
		r := a.InspectPath(candidate)
		if !r.Exists {
			return PathInspect{Error: "文件或目录不存在"}
		}
		return r
	}

	/* 2) 工作区内解析 */
	ws, err := workspaceFor(convId)
	if err != nil || ws == "" {
		return PathInspect{Error: "工作区不可用"}
	}

	/* 2a) ./ 或 ../ 开头:工作区内拼接(防逃逸) */
	if strings.HasPrefix(candidate, "./") || strings.HasPrefix(candidate, "../") {
		rel := filepath.FromSlash(candidate)
		full := filepath.Join(ws, rel)
		if !pathInWorkspace(ws, full) {
			return PathInspect{Error: "超出工作区范围"}
		}
		r := a.InspectPath(full)
		if !r.Exists {
			return PathInspect{Error: "文件或目录不存在"}
		}
		return r
	}

	/* 2b) 其余候选(单文件名 / 相对多段):工作区内查找匹配 */
	if found := findInWorkspace(ws, candidate); found != "" {
		r := a.InspectPath(found)
		if !r.Exists {
			return PathInspect{Error: "文件或目录不存在"}
		}
		return r
	}
	return PathInspect{Error: "工作区中未找到匹配"}
}

// isAbsoluteCandidate 判断候选是否为绝对路径:
// Windows 盘符(C:\ 或 C:/)、UNC(\\server\share)、unix 风格(/...) 或反斜杠绝对路径。
// 注意 drive-relative 形式(C:foo)不是绝对路径,不算。
func isAbsoluteCandidate(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	// C:\... 或 C:/...:盘符后必须跟 \ 或 /(排除 a:b 这类 drive-relative)
	if len(p) >= 3 && p[1] == ':' && isDriveLetter(p[0]) && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return true // UNC
	}
	return strings.HasPrefix(p, "/") // unix 风格
}

func isDriveLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// findInWorkspace 在工作区内查找候选路径:
// 先按相对路径直接拼接(如 "src/main.go"),不存在则把末段当文件名逐层搜索同名文件。
// 限制深度(6 层)与跳过重型/隐藏目录,防止大工作区递归过深卡顿。
func findInWorkspace(ws, candidate string) string {
	// 相对多段:先直接拼接尝试
	rel := filepath.FromSlash(candidate)
	direct := filepath.Join(ws, rel)
	if pathInWorkspace(ws, direct) {
		if _, err := os.Stat(direct); err == nil {
			return direct
		}
	}
	// 末段作为文件名,自底向上在工作区目录树中查找(最多 6 层)
	name := filepath.Base(filepath.FromSlash(candidate))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return ""
	}
	wsAbs := filepath.Clean(ws)
	var found string
	_ = filepath.WalkDir(ws, func(path string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if d.IsDir() {
			// 深度限制:超过 6 层不再深入
			rel, rerr := filepath.Rel(wsAbs, path)
			if rerr == nil && rel != "." && strings.Count(rel, string(filepath.Separator)) >= 6 {
				return filepath.SkipDir
			}
			// 跳过重型目录与隐藏目录
			if skipDirName(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(d.Name(), name) {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// skipDirName 是否跳过该目录(重型/生成物/隐藏,避免全树扫描过慢)
func skipDirName(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", "node_modules", ".venv", "venv", "__pycache__",
		"dist", "build", "target", ".next", ".nuxt", ".output", ".idea", ".vscode",
		".cache", "vendor", ".pytest_cache", ".mypy_cache":
		return true
	}
	return strings.HasPrefix(name, ".")
}

// OpenExternal 用系统默认程序打开文件或目录:
// Windows 用 explorer(文件走关联默认程序,目录开资源管理器);其余平台 xdg-open。
func (a *App) OpenExternal(path string) string {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	if path == "" {
		return "路径为空"
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("explorer.exe", path)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		if err := cmd.Start(); err != nil {
			return err.Error()
		}
		return ""
	}
	if err := exec.Command("xdg-open", path).Start(); err != nil {
		return err.Error()
	}
	return ""
}

// TextPreview 文本预览结果(前端弹出层展示)
type TextPreview struct {
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Error     string `json:"error"`
}

// ReadTextPreview 读取文本文件内容供前端自带预览层展示(≤1MB,GBK→UTF-8 容错)。
// 超过 1MB 返回错误(前端可提示改走默认程序打开)。
func (a *App) ReadTextPreview(path string) TextPreview {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return TextPreview{Error: "文件不可读"}
	}
	if info.Size() > textPreviewMax {
		return TextPreview{Error: "文件过大(超过 1MB),请改用默认程序打开"}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return TextPreview{Error: err.Error()}
	}
	content := decodeOutput(data) // 复用命令输出的 GBK→UTF-8 容错
	if len([]rune(content)) > textPreviewMax {
		content = string([]rune(content)[:textPreviewMax])
		return TextPreview{Content: content, Truncated: true}
	}
	return TextPreview{Content: content}
}
