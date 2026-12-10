package main

import (
	"os"
	"path/filepath"
	"testing"
)

/* ================= 工作区登记回读:前端 UI 索引的唯一重建来源 =================
 *
 * 背景(真实 bug):对话实际在 C:\...\bee-llm-chat 里干活(system prompt 与工具
 * 都按后端登记走),但界面状态栏显示「无工作区」、历史栏把它归进「临时对话」组。
 * 原因是前端 UI 状态索引里的 workspace 只是镜像,被一次外部写回丢掉了字段,
 * 而启动时没有任何地方按后端登记重建它 —— 丢了就永久错,三方对不上。
 *
 * RegisteredWorkspaces 就是那个重建来源:只读、不懒创建、不写 index.json。
 */

// 已登记的对话出现在快照里,未登记的不出现,且调用本身不产生任何副作用
func TestRegisteredWorkspacesSnapshot(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	const convID = "conv-registered"
	ws := a.CreateWorkspace(convID)
	if ws == "" {
		t.Fatal("CreateWorkspace 失败")
	}
	const convReuse = "conv-reuse"
	if got := a.ReuseWorkspace(convReuse, convID); got != ws {
		t.Fatalf("ReuseWorkspace = %q, want %q", got, ws)
	}

	got := a.RegisteredWorkspaces()
	if got[convID] != ws {
		t.Fatalf("快照缺少 %s: %v", convID, got)
	}
	if got[convReuse] != ws {
		t.Fatalf("复用同一工作区的对话也应在快照里: %v", got)
	}

	// 未登记的对话不得凭空出现(否则前端会回填出一个不存在的工作区)
	const convUnknown = "conv-never-registered"
	if _, ok := got[convUnknown]; ok {
		t.Fatalf("未登记对话不应出现在快照里: %v", got)
	}

	// 只读:不为未登记对话建目录,也不写 index.json
	root, err := workspaceRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, convUnknown)); !os.IsNotExist(err) {
		t.Fatalf("RegisteredWorkspaces 不应创建工作区目录: err=%v", err)
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := idx.get(convUnknown); ok {
		t.Fatal("RegisteredWorkspaces 不应登记新对话")
	}

	// 返回的是副本:调用方改动不得影响索引
	got[convID] = "x"
	idx2, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := idx2.get(convID); p != ws {
		t.Fatalf("改动返回的快照污染了索引: %q", p)
	}
}

// 空登记表(全新安装)返回空 map 而不是 nil:前端按 Object.entries 遍历,不区分两者
func TestRegisteredWorkspacesEmpty(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	got := a.RegisteredWorkspaces()
	if got == nil {
		t.Fatal("空登记表应返回空 map,不能是 nil")
	}
	if len(got) != 0 {
		t.Fatalf("全新数据目录不应有登记: %v", got)
	}
}
