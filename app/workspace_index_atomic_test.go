package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 工作区索引 index.json 的原子性与损坏恢复 =================
 *
 * 这张表是全项目唯一「丢了就不可自愈」的登记:前端 UI 状态里的 workspace 只是镜像。
 * 一旦半截 JSON 被当成空表,下一次懒创建 set 会把空表 merge 写回 → 全部登记消失,
 * 所有项目对话静默改道到临时工作区。
 */

// writeIndexFile 直接往 %AppData%\Felix\workspace\index.json(或其 .bak)写内容
func writeIndexFile(t *testing.T, suffix, content string) string {
	t.Helper()
	root, err := workspaceRoot()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, workspaceIndexFile+suffix)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// 正常保存:主文件原子写,并留下一份上一版作为 .bak
func TestWorkspaceIndexKeepsBackup(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-idx-bak"
	if ws := a.CreateWorkspace(conv); ws == "" {
		t.Fatal("创建工作区失败")
	}
	// 第二次保存才会留下 .bak(第一次时旧文件还不存在)
	if ws := a.CreateWorkspace("conv-idx-bak-2"); ws == "" {
		t.Fatal("创建工作区失败")
	}
	root, err := workspaceRoot()
	if err != nil {
		t.Fatal(err)
	}
	bak := filepath.Join(root, workspaceIndexFile+".bak")
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("保存索引后应留下 .bak: %v", err)
	}
	// .bak 必须是合法 JSON(否则下次损坏时没有可用备份)
	data, err := os.ReadFile(bak)
	if err != nil || !json.Valid(data) {
		t.Fatalf(".bak 不是合法 JSON: %v %q", err, string(data))
	}
}

// 主文件被截断(半截 JSON):回读 .bak,而不是静默当空表
func TestWorkspaceIndexCorruptFallsBackToBackup(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	good := `{"workspaces":{"conv-a":"C:\\ws\\a","conv-b":"C:\\ws\\b"}}`
	writeIndexFile(t, ".bak", good)
	writeIndexFile(t, "", `{"workspaces":{"conv-a":"C:\\ws\`)

	got := a.RegisteredWorkspaces()
	if got["conv-a"] != `C:\ws\a` || got["conv-b"] != `C:\ws\b` {
		t.Fatalf("损坏时应回读 .bak, got %#v", got)
	}
	// 回读后照常可写:登记能正常延续
	if ws := a.CreateWorkspace("conv-c"); ws == "" {
		t.Fatal("恢复后新建工作区应成功")
	}
	if got := a.RegisteredWorkspaces(); got["conv-c"] == "" {
		t.Fatalf("恢复后的登记丢了: %#v", got)
	}
}

// 主文件损坏且没有备份:拒绝写入,原文件内容原样保留(不能被空表覆盖成「只剩一条」)
func TestWorkspaceIndexCorruptWithoutBackupRefusesWrite(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	broken := `{"workspaces":{"conv-a":"C:\\ws\\a","conv-b":"C:\\w`
	p := writeIndexFile(t, "", broken)

	// 懒创建会走到 set:必须失败而不是拿空表 merge 写回
	_ = a.CreateWorkspace("conv-new")

	after, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("损坏的主文件不该消失: %v", err)
	}
	if string(after) != broken {
		t.Fatalf("损坏的索引被改写了:\n before=%q\n after=%q", broken, string(after))
	}
	if !strings.HasPrefix(string(after), `{"workspaces":{"conv-a":`) {
		t.Fatalf("原有登记被抹掉: %q", string(after))
	}
}
