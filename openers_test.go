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
