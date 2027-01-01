package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 记忆面板 API:读三份常驻上下文、整体保存、体积预算与 scope 校验。
func TestMemoryAPI(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	// 1. 未写过:三份都空,工作区懒创建,全局路径指向 %AppData%\Felix
	snap, err := a.GetMemories("conv-mem")
	if err != nil {
		t.Fatalf("GetMemories 失败: %v", err)
	}
	if snap.WorkspacePath == "" || snap.Agents.Path == "" || snap.Project.Path == "" || snap.Global.Path == "" {
		t.Fatalf("路径缺失: %+v", snap)
	}
	if snap.Agents.Exists || snap.Project.Exists || snap.Global.Exists {
		t.Fatalf("初始应都未创建: %+v", snap)
	}
	if snap.Project.Budget != memoryBudgetProject || snap.Global.Budget != memoryBudgetGlobal {
		t.Fatalf("预算口径不符: %+v", snap)
	}
	if snap.Agents.Budget != 0 {
		t.Fatalf("项目规范不应设体积上限: %+v", snap.Agents)
	}
	if filepath.Base(snap.Agents.Path) != agentsFile || filepath.Base(snap.Project.Path) != memoryFile || filepath.Base(snap.Global.Path) != globalMemoryFile {
		t.Fatalf("文件名不符: %s / %s / %s", snap.Agents.Path, snap.Project.Path, snap.Global.Path)
	}
	// 项目规范与工作区记忆同目录(都是当前工作区内的文件)
	if filepath.Dir(snap.Agents.Path) != snap.WorkspacePath || filepath.Dir(snap.Project.Path) != snap.WorkspacePath {
		t.Fatalf("工作区文件应落在工作区目录内: %+v", snap)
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

	// 3b. 保存项目规范:落盘到工作区 AGENTS.md,并进入下一轮 system prompt
	if _, err := a.SaveMemory("conv-mem", "agents", "# 规范\r\n构建:wails build\r\n"); err != nil {
		t.Fatalf("保存项目规范失败: %v", err)
	}
	snap, err = a.GetMemories("conv-mem")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snap.Agents.Content, "\r") || !strings.Contains(snap.Agents.Content, "wails build") {
		t.Fatalf("项目规范应落盘为 LF 且内容正确: %q", snap.Agents.Content)
	}
	if onDisk := readWorkspaceFile(snap.WorkspacePath, agentsFile); !strings.Contains(onDisk, "wails build") {
		t.Fatalf("AGENTS.md 未落盘: %q", onDisk)
	}
	if !strings.Contains(workspaceMemory(snap.WorkspacePath), "wails build") {
		t.Fatal("保存项目规范后 system prompt 应包含它")
	}
	// 项目规范不设上限,写长内容不该被拒(同时也不该溢到记忆文件里)
	long := strings.Repeat("- 一段很长的项目规范\n", 200)
	if _, err := a.SaveMemory("conv-mem", "agents", long); err != nil {
		t.Fatalf("项目规范不应受记忆预算限制: %v", err)
	}
	if s, _ := a.GetMemories("conv-mem"); strings.Contains(s.Project.Content, "一段很长的项目规范") {
		t.Fatal("项目规范不应写进工作区记忆")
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
		if snap.Agents.Path != "" || snap.Agents.Content != "" {
			t.Fatalf("convId=%q 不该解析出项目规范: %+v", convId, snap.Agents)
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
		if _, err := a.SaveMemory(convId, "agents", "x"); err == nil {
			t.Fatalf("convId=%q 写项目规范应拒绝", convId)
		}
	}
}
