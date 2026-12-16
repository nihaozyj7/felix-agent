package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ListWorkspaceOpeners 必须包含资源管理器且 id 唯一
func TestListWorkspaceOpeners(t *testing.T) {
	a := &App{}
	list := a.ListWorkspaceOpeners()
	if len(list) == 0 {
		t.Fatal("打开方式列表为空,至少应包含系统资源管理器")
	}
	if list[0].ID != "explorer" || list[0].Kind != "explorer" {
		t.Fatalf("第一项应为资源管理器,实际为 %+v", list[0])
	}
	if runtime.GOOS == "windows" && list[0].Name != "资源管理器" {
		t.Fatalf("Windows 下应为资源管理器,实际 %q", list[0].Name)
	}
	seen := map[string]bool{}
	for _, o := range list {
		if o.ID == "" || o.Name == "" {
			t.Fatalf("打开方式字段不完整:%+v", o)
		}
		if seen[o.ID] {
			t.Fatalf("打开方式 id 重复:%q", o.ID)
		}
		seen[o.ID] = true
		t.Logf("探测到打开方式:%s(%s)", o.Name, o.ID)
	}
}

// 未安装的候选应解析为空(绝对路径不存在 + PATH 找不到命令 + 通配无匹配)
func TestResolveOpenerExeMissing(t *testing.T) {
	d := openerDef{
		id:    "no-such-ide",
		name:  "不存在的编辑器",
		kind:  "ide",
		paths: []string{os.TempDir() + "/bee-no-such-dir/nope.exe", os.TempDir() + "/bee-no-such-*/nope.exe"},
		cmd:   []string{"bee-no-such-command-xyz"},
	}
	if got := resolveOpenerExe(d); got != "" {
		t.Fatalf("未安装的候选应解析为空,实际得到 %q", got)
	}
}

// 打开目录的命令不得带任何「隐藏」启动标志:
// HideWindow(STARTF_USESHOWWINDOW + SW_HIDE)会被 explorer 继承,
// 窗口虽然起来了但不可见 = 用户看到的「点了没反应」。
func TestOpenDirCmdNoHideWindow(t *testing.T) {
	dirs := []string{
		`C:\Users\tester\AppData\Roaming\Felix\workspace\conv-1`,
		os.TempDir(),
	}
	for _, dir := range dirs {
		cmd := openDirCmd(dir)
		if len(cmd.Args) == 0 {
			t.Fatalf("打开目录命令缺少参数:%q", dir)
		}
		if got := cmd.Args[len(cmd.Args)-1]; got != dir {
			t.Fatalf("命令最后一个参数应为目标目录,期望 %q 实际 %q", dir, got)
		}
		if cmd.SysProcAttr != nil {
			t.Fatalf("打开目录(目录 %q)不应设置 SysProcAttr,实际 %+v", dir, cmd.SysProcAttr)
		}
	}
}

// GUI 程序(.exe)直接启动、不设隐藏标志;控制台启动器(.cmd/.bat)才经 cmd.exe 静默中转
func TestStartCmdHiddenOnlyForConsoleLauncher(t *testing.T) {
	guiCases := []string{`C:\fake\Code.exe`, `C:\fake\idea64.exe`}
	for _, exe := range guiCases {
		cmd := startCmd(exe, `C:\ws\conv-1`)
		if cmd.SysProcAttr != nil {
			t.Fatalf("GUI 程序 %q 不应设置 SysProcAttr(会导致窗口不可见),实际 %+v", exe, cmd.SysProcAttr)
		}
		if cmd.Args[0] != exe {
			t.Fatalf("GUI 程序 %q 应直接启动,实际命令 %v", exe, cmd.Args)
		}
	}
	if runtime.GOOS != "windows" {
		return
	}
	cmd := startCmd(`C:\fake\code.cmd`, `C:\ws\conv-1`)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("控制台启动器应设置隐藏窗口,实际 %+v", cmd.SysProcAttr)
	}
	if !strings.Contains(cmd.SysProcAttr.CmdLine, `"C:\fake\code.cmd"`) {
		t.Fatalf("控制台启动器命令行应包含引号包裹的启动器路径,实际 %q", cmd.SysProcAttr.CmdLine)
	}
}

// 控制台启动器(.cmd/.bat)的命令行必须走 cmd /s /c + 外层引号包裹:
// os/exec 按 CRT 规则把内嵌引号转义成 `\"`,而 cmd.exe 不认这种转义,
// 「启动器路径含空格 + 目标路径含空格」时拼出的四条引号会让 cmd 剥掉整串首尾引号、
// 路径被截断(见 proc_windows.go 的说明)。这里断言两个带空格的路径各自被引号包裹。
func TestStartCmdLauncherQuotingWithSpaces(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 有 cmd.exe 中转")
	}
	exe := `C:\Program Files\Microsoft VS Code\bin\code.cmd`
	target := `C:\Users\me\AppData\Roaming\Felix\workspace\my conv`
	cmd := startCmd(exe, target)
	if cmd.SysProcAttr == nil {
		t.Fatalf("控制台启动器应带 SysProcAttr,实际 nil")
	}
	want := `cmd /s /c ""` + exe + `" "` + target + `""`
	if cmd.SysProcAttr.CmdLine != want {
		t.Fatalf("命令行不符合 /s /c 形式:\n期望 %q\n实际 %q", want, cmd.SysProcAttr.CmdLine)
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatalf("控制台启动器必须隐藏窗口,实际 %+v", cmd.SysProcAttr)
	}
}

// 用 cmd.exe 执行临时批处理(兜底 shell)同样必须是 /s /c 形式,
// 否则 %TEMP% 路径含空格/& 时脚本路径会被拆坏。
func TestCmdScriptCommandQuoting(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd 兜底 shell 只存在于 Windows")
	}
	script := `C:\Users\a b\AppData\Local\Temp\felix-cmd-1.cmd`
	cmd := cmdScriptCommand(script)
	if cmd.SysProcAttr == nil {
		t.Fatalf("cmd 脚本命令应带 SysProcAttr,实际 nil")
	}
	if want := `cmd /s /c ""` + script + `""`; cmd.SysProcAttr.CmdLine != want {
		t.Fatalf("命令行不符合 /s /c 形式:\n期望 %q\n实际 %q", want, cmd.SysProcAttr.CmdLine)
	}
}

// 候选定义应包含常见 IDE,且 id 不重复
func TestOpenerDefs(t *testing.T) {
	defs := openerDefs()
	if len(defs) == 0 {
		t.Fatal("候选打开方式为空")
	}
	seen := map[string]bool{}
	for _, d := range defs {
		if d.id == "" || d.name == "" || d.kind == "" {
			t.Fatalf("候选字段不完整:%+v", d)
		}
		if seen[d.id] {
			t.Fatalf("候选 id 重复:%q", d.id)
		}
		seen[d.id] = true
		if len(d.paths) == 0 && len(d.cmd) == 0 {
			t.Fatalf("候选 %q 既无路径也无命令,无法探测", d.id)
		}
	}
	if !seen["code"] {
		t.Fatal("候选中应包含 VS Code")
	}
	if !seen["winc"] {
		t.Fatal("候选中应包含 Winc")
	}
}

// 便携版 Winc(解压在 %USERPROFILE%\Application\Winc-<版本>/ 下,不在 PATH)
// 必须能被探测到:通的 * 通配要按「文件存在即用」命中 winc.exe。
func TestOpenerDefsWincPortable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("便携版 Winc 的探测路径只在 Windows 分支")
	}
	root := t.TempDir()
	exe := filepath.Join(root, "Application", "Winc-0.3.601-windows-x64-portable", "winc.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", root)
	// 清掉其它候选根,确保命中便携路径(避免本机真装了 Winc 干扰断言)
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "no-localapp"))
	t.Setenv("ProgramFiles", filepath.Join(root, "no-progfiles"))
	t.Setenv("ProgramFiles(x86)", filepath.Join(root, "no-progfiles86"))
	t.Setenv("PATH", "")

	got := ""
	for _, d := range openerDefs() {
		if d.id == "winc" {
			got = resolveOpenerExe(d)
			break
		}
	}
	if got != exe {
		t.Fatalf("便携版 Winc 应探测到 %q,实际 %q", exe, got)
	}
}
