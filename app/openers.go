package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

/* ================= 「打开工作区」方式探测 =================
 *
 * 顶栏「打开工作区」下拉列出本机可用的打开方式:
 *   - 系统资源管理器(恒存在,排第一)
 *   - 探测到的常用 IDE / 编辑器(VS Code / Cursor / Winc / JetBrains 全家桶 / Sublime 等)
 *
 * 探测只做「文件是否存在 / PATH 能否找到命令」判断,不启动任何进程;
 * 真正打开由用户点击触发(OpenWorkspaceWith),越出工作区也允许(用户主动操作)。
 */

// WorkspaceOpener 一种打开工作区的方式(前端下拉项)
type WorkspaceOpener struct {
	ID   string `json:"id"`   // 稳定标识:explorer / code / cursor / ...
	Name string `json:"name"` // 展示名:资源管理器 / VS Code / ...
	Kind string `json:"kind"` // explorer(资源管理器) | ide(编辑器/IDE)
}

// openerDef 候选打开方式的描述(探测用)
type openerDef struct {
	id   string
	name string
	kind string
	// cmd PATH 中的命令名(依次尝试)
	cmd []string
	// paths 绝对路径候选(支持环境变量展开与 * 通配)
	paths []string
}

// jetBrainsProducts JetBrains 系列产品(命令行启动器文件名固定为 <产品>64.exe)
var jetBrainsProducts = []struct{ id, name, exe string }{
	{"idea", "IntelliJ IDEA", "idea64.exe"},
	{"pycharm", "PyCharm", "pycharm64.exe"},
	{"webstorm", "WebStorm", "webstorm64.exe"},
	{"goland", "GoLand", "goland64.exe"},
	{"clion", "CLion", "clion64.exe"},
	{"rider", "Rider", "rider64.exe"},
	{"phpstorm", "PhpStorm", "phpstorm64.exe"},
	{"rustrover", "RustRover", "rustrover64.exe"},
}

// openerDefs 候选打开方式(windows:按常见安装位置 + PATH 探测;其他平台走命令)
func openerDefs() []openerDef {
	if runtime.GOOS != "windows" {
		return []openerDef{
			{id: "code", name: "VS Code", kind: "ide", cmd: []string{"code"}},
			{id: "cursor", name: "Cursor", kind: "ide", cmd: []string{"cursor"}},
			{id: "winc", name: "Winc", kind: "ide", cmd: []string{"winc"}},
			{id: "code-insiders", name: "VS Code Insiders", kind: "ide", cmd: []string{"code-insiders"}},
			{id: "sublime", name: "Sublime Text", kind: "ide", cmd: []string{"subl"}},
			{id: "idea", name: "IntelliJ IDEA", kind: "ide", cmd: []string{"idea"}},
			{id: "pycharm", name: "PyCharm", kind: "ide", cmd: []string{"pycharm"}},
		}
	}
	localApp := os.Getenv("LOCALAPPDATA")
	progFiles := os.Getenv("ProgramFiles")
	progFilesX86 := os.Getenv("ProgramFiles(x86)")
	userProfile := os.Getenv("USERPROFILE")
	join := func(base string, elem ...string) string {
		if base == "" {
			return ""
		}
		return filepath.Join(append([]string{base}, elem...)...)
	}

	defs := []openerDef{
		{
			id: "code", name: "VS Code", kind: "ide",
			cmd: []string{"code.cmd", "code.exe"},
			paths: []string{
				join(localApp, "Programs", "Microsoft VS Code", "Code.exe"),
				join(progFiles, "Microsoft VS Code", "Code.exe"),
				join(progFilesX86, "Microsoft VS Code", "Code.exe"),
			},
		},
		{
			id: "cursor", name: "Cursor", kind: "ide",
			cmd: []string{"cursor.cmd", "cursor.exe"},
			paths: []string{
				join(localApp, "Programs", "cursor", "Cursor.exe"),
				join(localApp, "Programs", "Cursor", "Cursor.exe"),
				join(progFiles, "Cursor", "Cursor.exe"),
			},
		},
		{
			id: "code-insiders", name: "VS Code Insiders", kind: "ide",
			cmd: []string{"code-insiders.cmd"},
			paths: []string{
				join(localApp, "Programs", "Microsoft VS Code Insiders", "Code - Insiders.exe"),
				join(progFiles, "Microsoft VS Code Insiders", "Code - Insiders.exe"),
			},
		},
		{
			id: "trae", name: "Trae", kind: "ide",
			cmd: []string{"trae.cmd"},
			paths: []string{
				join(localApp, "Programs", "Trae", "Trae.exe"),
				join(progFiles, "Trae", "Trae.exe"),
			},
		},
		{
			id: "windsurf", name: "Windsurf", kind: "ide",
			cmd: []string{"windsurf.cmd"},
			paths: []string{
				join(localApp, "Programs", "Windsurf", "Windsurf.exe"),
				join(progFiles, "Windsurf", "Windsurf.exe"),
			},
		},
		{
			// Winc(开源 Rust 编辑器,winc.si):安装器/winget/Scoop 会把 winc 放进 PATH,
			// 便携 ZIP 不放(用户自己解压到任意目录,例如 %USERPROFILE%\Application\Winc-<版本>-...)。
			// 便携式的 winc.exe 旁边有 data 目录,直接 `winc.exe <目录>` 即可打开工作区
			// (与 DSH 的 open-with-winc 插件同一调用方式;不用 --launcher,Start 本就不等待)。
			id: "winc", name: "Winc", kind: "ide",
			cmd: []string{"winc.exe", "winc.cmd"},
			paths: []string{
				join(localApp, "Programs", "winc", "winc.exe"),
				join(localApp, "winc", "winc.exe"),
				join(progFiles, "winc", "winc.exe"),
				join(progFilesX86, "winc", "winc.exe"),
				join(userProfile, "scoop", "apps", "winc", "current", "winc.exe"),
				join(userProfile, "Application", "Winc-*", "winc.exe"),
				join(userProfile, "Application", "winc-*", "winc.exe"),
			},
		},
		{
			id: "sublime", name: "Sublime Text", kind: "ide",
			cmd: []string{"subl.exe", "sublime_text.exe"},
			paths: []string{
				join(progFiles, "Sublime Text", "sublime_text.exe"),
				join(progFiles, "Sublime Text 3", "sublime_text.exe"),
				join(progFilesX86, "Sublime Text", "sublime_text.exe"),
			},
		},
		{
			id: "notepadpp", name: "Notepad++", kind: "ide",
			cmd: []string{"notepad++.exe"},
			paths: []string{
				join(progFiles, "Notepad++", "notepad++.exe"),
				join(progFilesX86, "Notepad++", "notepad++.exe"),
			},
		},
	}

	// JetBrains 系列:Toolbox 安装(localApp\JetBrains\Toolbox\apps\*\ch-*\*\bin\<exe>)
	// 与独立安装器(progFiles\JetBrains\<产品> <版本>\bin\<exe>)两种布局都探一遍。
	for _, p := range jetBrainsProducts {
		defs = append(defs, openerDef{
			id: p.id, name: p.name, kind: "ide",
			paths: []string{
				join(localApp, "JetBrains", "Toolbox", "apps", "*", "ch-*", "*", "bin", p.exe),
				join(progFiles, "JetBrains", "*", "bin", p.exe),
			},
		})
	}
	return defs
}

// resolveOpenerExe 解析候选的实际可执行文件路径(空串 = 未安装)
// 优先绝对路径(存在即用,支持 * 通配),其次 PATH 中的命令名。
func resolveOpenerExe(d openerDef) string {
	for _, p := range d.paths {
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, "*?[") {
			matches, err := filepath.Glob(p)
			if err != nil {
				continue
			}
			for _, m := range matches {
				if info, err := os.Stat(m); err == nil && !info.IsDir() {
					return m
				}
			}
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	for _, c := range d.cmd {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// ListWorkspaceOpeners 列出本机可用的「打开工作区」方式:
// 第一项恒为系统资源管理器,随后是探测到的 IDE/编辑器(只返回真实存在的)。
func (a *App) ListWorkspaceOpeners() []WorkspaceOpener {
	explorer := "资源管理器"
	if runtime.GOOS == "darwin" {
		explorer = "访达"
	}
	out := []WorkspaceOpener{{ID: "explorer", Name: explorer, Kind: "explorer"}}
	seen := map[string]bool{}
	for _, d := range openerDefs() {
		if seen[d.id] {
			continue
		}
		if resolveOpenerExe(d) == "" {
			continue
		}
		seen[d.id] = true
		out = append(out, WorkspaceOpener{ID: d.id, Name: d.name, Kind: d.kind})
	}
	return out
}

// OpenWorkspaceWith 以指定方式打开对话工作区(openerId 见 ListWorkspaceOpeners)。
// 返回 Path = 实际打开的工作区路径;Error 非空表示未能打开。
func (a *App) OpenWorkspaceWith(convId, openerID string) WorkspaceOpenResult {
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return WorkspaceOpenResult{Error: "当前对话没有可用工作区"}
	}
	if openerID == "" || openerID == "explorer" {
		openDirWithSystem(ws)
		return WorkspaceOpenResult{Path: ws}
	}
	for _, d := range openerDefs() {
		if d.id != openerID {
			continue
		}
		exe := resolveOpenerExe(d)
		if exe == "" {
			return WorkspaceOpenResult{Error: "未找到 " + d.name + ",可能已卸载"}
		}
		if err := startWithPath(exe, ws); err != nil {
			return WorkspaceOpenResult{Error: d.name + " 启动失败:" + err.Error()}
		}
		return WorkspaceOpenResult{Path: ws}
	}
	return WorkspaceOpenResult{Error: "未知的打开方式:" + openerID}
}

// startWithPath 启动程序并把工作区路径作为唯一参数传入。
// Windows 下 .cmd/.bat(PATH 里命中的命令行启动器,如 code.cmd)需经 cmd.exe 执行,
// 这类控制台程序会弹出黑色窗口,统一用 hideWindow 静默启动。
//
// 注意:真正的 GUI 程序(Code.exe / idea64.exe / explorer.exe ...)**绝不能**套 hideWindow——
// hideWindow 会设置 STARTF_USESHOWWINDOW + SW_HIDE,这个「隐藏」状态会被 GUI 程序继承,
// 表现就是「程序确实起来了,但窗口看不见」(见 openDirWithSystem 的说明)。
func startWithPath(exe, target string) error {
	return startCmd(exe, target).Start()
}

// startCmd 构造启动命令(startWithPath 的实现,抽出来便于单测断言启动参数)。
func startCmd(exe, target string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(exe)) {
		case ".cmd", ".bat":
			// 必须用 /s /c 显式拼命令行:exe 与 target 都含空格时(如
			// C:\Program Files\Microsoft VS Code\bin\code.cmd + 带空格的工作区),
			// 把参数交给 exec.Command 会拼出四条引号,cmd 剥掉整串首尾引号后路径被截断
			// (见 proc_windows.go 的说明)。
			return cmdLauncherCommand(exe, target)
		}
	}
	return exec.Command(exe, target)
}

// openDirCmd 构造「用系统文件管理器打开目录」的命令(抽出来便于单测断言启动参数)。
// explorer.exe / open / xdg-open 都是 GUI 程序,命令不得带 HideWindow。
func openDirCmd(dir string) *exec.Cmd {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("explorer", dir)
	case "darwin":
		return exec.Command("open", dir)
	default:
		return exec.Command("xdg-open", dir)
	}
}

// openDirWithSystem 用系统文件管理器打开目录(不等待,避免阻塞 UI)
func openDirWithSystem(dir string) {
	// 坏路径不交给 explorer:ShellExecute 失败时 shell32 会弹「Windows 找不到 'xxx' 文件」
	// 对话框(见 openpath.go OpenExternal 的说明),这里静默跳过。
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return
	}
	// 历史坑:这里曾给 explorer 套 hideWindow 以防「借 cmd 中转时闪黑窗」,
	// 结果 explorer 继承 SW_HIDE 后窗口完全不显示 → 用户看到的是「点了没反应」。
	// explorer 是 GUI 程序,从 GUI 进程启动本来就不会弹控制台,无需任何隐藏标志。
	_ = openDirCmd(dir).Start()
}
