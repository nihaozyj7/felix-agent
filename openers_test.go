package main

import (
	"os"
	"runtime"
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
	if len(cmd.Args) < 3 || cmd.Args[0] != "cmd.exe" || cmd.Args[1] != "/c" {
		t.Fatalf("控制台启动器应经 cmd.exe /c 执行,实际 %v", cmd.Args)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("控制台启动器应设置隐藏窗口,实际 %+v", cmd.SysProcAttr)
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
}
