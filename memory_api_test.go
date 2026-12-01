package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 记忆面板 API:读两份记忆、整体保存、体积预算与 scope 校验。
func TestMemoryAPI(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	// 1. 未写过:两份都空,工作区懒创建,全局路径指向 %AppData%\Felix
	snap, err := a.GetMemories("conv-mem")
	if err != nil {
		t.Fatalf("GetMemories 失败: %v", err)
	}
	if snap.WorkspacePath == "" || snap.Project.Path == "" || snap.Global.Path == "" {
		t.Fatalf("路径缺失: %+v", snap)
	}
	if snap.Project.Exists || snap.Global.Exists {
		t.Fatalf("初始应都未创建: %+v", snap)
	}
	if snap.Project.Budget != memoryBudgetProject || snap.Global.Budget != memoryBudgetGlobal {
		t.Fatalf("预算口径不符: %+v", snap)
	}
	if filepath.Base(snap.Project.Path) != memoryFile || filepath.Base(snap.Global.Path) != globalMemoryFile {
		t.Fatalf("文件名不符: %s / %s", snap.Project.Path, snap.Global.Path)
	}

	// 2. 保存工作区记忆(CRLF 归一成 LF,回读一致)
	note := "- 用户要求每轮先跑 go vet\n- 前端用 Vue 3"
	saved, err := a.SaveMemory("conv-mem", "project", strings.ReplaceAll(note, "\n", "\r\n"))
	if err != nil {
		t.Fatalf("保存工作区记忆失败: %v", err)
	}
	if saved.Content != note+"\n" && saved.Content != note {
		t.Fatalf("保存内容不符: %q", saved.Content)
	}
	if !saved.Exists || saved.Used != len(saved.Content) {
		t.Fatalf("保存后快照不符: %+v", saved)
	}
	onDisk, err := os.ReadFile(snap.Project.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(onDisk), "\r") {
		t.Fatalf("落盘应统一为 LF: %q", onDisk)
	}
	// 下一次注入 system prompt 应立即看到这条记忆(面板改完即生效)
	if !strings.Contains(workspaceMemory(snap.WorkspacePath), "每轮先跑 go vet") {
		t.Fatalf("保存后 system prompt 未包含新记忆: %q", workspaceMemory(snap.WorkspacePath))
	}

	// 3. 保存全局记忆,与工作区互不影响
	if _, err := a.SaveMemory("conv-mem", "global", "- 全局:本机 shell 是 pwsh\n"); err != nil {
		t.Fatalf("保存全局记忆失败: %v", err)
	}
	if g := globalMemoryText(); !strings.Contains(g, "本机 shell 是 pwsh") {
		t.Fatalf("全局记忆未落盘: %q", g)
	}
	snap, err = a.GetMemories("conv-mem")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.Project.Content, "每轮先跑 go vet") || strings.Contains(snap.Global.Content, "每轮先跑 go vet") {
		t.Fatalf("两份记忆串了: %+v", snap)
	}

	// 4. 超预算拒绝(工作区 8KB / 全局 4KB),且原文件不被覆盖
	big := strings.Repeat("- 很长的记忆条目\n", memoryBudgetGlobal/10)
	if _, err := a.SaveMemory("conv-mem", "global", big); err == nil {
		t.Fatal("超预算应拒绝保存")
	}
	if g := globalMemoryText(); !strings.Contains(g, "本机 shell 是 pwsh") {
		t.Fatalf("拒绝后原内容不应被改动: %q", g)
	}

	// 5. 空内容 = 清空
	if _, err := a.SaveMemory("conv-mem", "project", ""); err != nil {
		t.Fatalf("清空失败: %v", err)
	}
	if s, _ := a.GetMemories("conv-mem"); strings.TrimSpace(s.Project.Content) != "" {
		t.Fatalf("清空后仍有内容: %q", s.Project.Content)
	}

	// 6. scope 非法
	if _, err := a.SaveMemory("conv-mem", "elsewhere", "x"); err == nil {
		t.Fatal("非法 scope 应报错")
	}
}

// 没有对话(应用刚启动、还没选对话时打开记忆面板):读全局记忆仍然可用,工作区记忆只读。
func TestMemoryAPIWithoutConversation(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	dir, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, globalMemoryFile), []byte("- 全局:本机 shell 是 pwsh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, convId := range []string{"", "   ", "../逃逸"} {
		snap, err := a.GetMemories(convId)
		if err != nil {
			t.Fatalf("convId=%q 不该报错: %v", convId, err)
		}
		if snap.Project.Path != "" || snap.Project.Content != "" {
			t.Fatalf("convId=%q 不该解析出工作区记忆: %+v", convId, snap.Project)
		}
		if snap.Project.Budget != memoryBudgetProject {
			t.Fatalf("convId=%q 预算口径应仍然给出: %+v", convId, snap.Project)
		}
		if !strings.Contains(snap.Global.Content, "本机 shell 是 pwsh") {
			t.Fatalf("convId=%q 时全局记忆应可读: %q", convId, snap.Global.Content)
		}
		if _, err := a.SaveMemory(convId, "project", "x"); err == nil {
			t.Fatalf("convId=%q 写工作区记忆应拒绝", convId)
		}
	}
}
