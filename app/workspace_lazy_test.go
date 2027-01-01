package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

/* ================= 工作区登记:读路径无副作用 + 懒创建不覆盖 =================
 *
 * 背景(真实 bug):新建对话时前端会并发发出两个 IPC —— ReuseWorkspace(把新对话
 * 登记到当前项目文件夹)与 ReadPlanTasks(任务面板刷新)。后者当时走 workspaceFor
 * 的懒创建,读盘时还没看到登记,于是创建并写入了 %AppData%\Felix\workspace\<id>,
 * 后写盘覆盖了项目登记 → 界面上新对话在项目组里,agent 实际却在临时工作区干活,
 * 且再点「组内新建」会以它为准,整个项目的工作区被"感染"成临时。
 */

// 只读接口不得为未登记的对话创建目录、也不得写 index.json
func TestReadOnlyWorkspaceAPIsDoNotRegister(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	const convID = "conv-readonly"
	root, err := workspaceRoot()
	if err != nil {
		t.Fatal(err)
	}

	// 任务面板(每次切换对话都会调)
	if snap := a.ReadPlanTasks(convID); snap.Exists || snap.Path != "" {
		t.Fatalf("ReadPlanTasks 对未登记对话应返回空快照: %+v", snap)
	}
	// @ 文件清单
	if list := a.ListWorkspaceFiles(convID); list.Root != "" || list.Error == "" {
		t.Fatalf("ListWorkspaceFiles 对未登记对话不应给出工作区: %+v", list)
	}
	// 附件读取/预览/另存:工作区不存在即不可用
	if r := a.ReadAttachment(convID, "x.txt"); r.Error == "" {
		t.Fatal("ReadAttachment 不应在未登记对话上成功")
	}
	if r := a.ReadInlineHtml(convID, "x.html"); r.Error == "" {
		t.Fatal("ReadInlineHtml 不应在未登记对话上成功")
	}
	if got := a.OpenWorkspaceInExplorer(convID); got != "" {
		t.Fatalf("OpenWorkspaceInExplorer 不应返回路径: %q", got)
	}
	if r := a.OpenWorkspaceWith(convID, "explorer"); r.Error == "" {
		t.Fatal("OpenWorkspaceWith 不应在未登记对话上成功")
	}
	if got := a.SaveAttachment(convID, filepath.Join(root, convID, "x.txt")); got != "" {
		t.Fatalf("SaveAttachment 不应在未登记对话上成功: %q", got)
	}

	// 关键断言:登记表里没有它,磁盘上也没有为它建目录
	if p := testWorkspacePath(convID); p != "" {
		t.Fatalf("只读接口不应登记工作区,实际登记为 %q", p)
	}
	if _, err := os.Stat(filepath.Join(root, convID)); !os.IsNotExist(err) {
		t.Fatalf("只读接口不应创建工作区目录: err=%v", err)
	}
}

// 显式登记(ReuseWorkspace)之后,懒创建必须沿用已登记路径,不得改成临时目录
func TestLazyWorkspaceKeepsExplicitRegistration(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	proj := t.TempDir()
	src := a.CreateWorkspace("conv-src")
	if src == "" {
		t.Fatal("建源工作区失败")
	}
	// 源对话改成指向真实项目文件夹(模拟「打开文件夹」得到的对话)
	if err := (&workspaceIndex{}).set("conv-src", proj); err != nil {
		t.Fatal(err)
	}

	const convID = "conv-new"
	if got := a.ReuseWorkspace(convID, "conv-src"); got != proj {
		t.Fatalf("ReuseWorkspace = %q, want %q", got, proj)
	}
	// 之后的懒创建(agent 工具/记忆面板等写路径)必须看到并沿用项目文件夹
	got, err := workspaceFor(convID)
	if err != nil {
		t.Fatal(err)
	}
	if got != proj {
		t.Fatalf("workspaceFor = %q, want 已登记的项目文件夹 %q", got, proj)
	}
	if p := testWorkspacePath(convID); p != proj {
		t.Fatalf("登记被改写为 %q, want %q", p, proj)
	}
	// 临时目录不该被创建出来
	root, _ := workspaceRoot()
	if _, err := os.Stat(filepath.Join(root, convID)); !os.IsNotExist(err) {
		t.Fatalf("不应创建临时工作区目录: err=%v", err)
	}
}

// ReuseWorkspacePath:空分组下新建对话(组里已没有对话可当复用来源),按路径登记。
// 目录被用户删掉时重建空目录,而不是失败。
func TestReuseWorkspacePathRegistersExistingFolder(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	proj := filepath.Join(t.TempDir(), "projA")
	const convID = "conv-path-1"
	if got := a.ReuseWorkspacePath(convID, proj); got != proj {
		t.Fatalf("ReuseWorkspacePath = %q, want %q", got, proj)
	}
	if p := testWorkspacePath(convID); p != proj {
		t.Fatalf("登记为 %q, want %q", p, proj)
	}
	if st, err := os.Stat(proj); err != nil || !st.IsDir() {
		t.Fatalf("目录应被创建: err=%v", err)
	}
	if got := a.ReuseWorkspacePath("", proj); got != "" {
		t.Fatalf("空对话 id 应拒绝,实际 %q", got)
	}
	if got := a.ReuseWorkspacePath(convID, "  "); got != "" {
		t.Fatalf("空路径应拒绝,实际 %q", got)
	}
}

// 并发:懒创建与显式登记同时发生,最终登记必须是显式的项目文件夹(修复前会偶发被覆盖)
func TestConcurrentLazyCreateDoesNotOverrideReuse(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	proj := t.TempDir()
	if a.CreateWorkspace("conv-src") == "" {
		t.Fatal("建源工作区失败")
	}
	if err := (&workspaceIndex{}).set("conv-src", proj); err != nil {
		t.Fatal(err)
	}

	const rounds = 40
	for i := 0; i < rounds; i++ {
		convID := "conv-race-" + itoa(i)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = workspaceFor(convID) // 懒创建(如任务面板/agent)
		}()
		go func() {
			defer wg.Done()
			a.ReuseWorkspace(convID, "conv-src") // 显式登记到项目文件夹
		}()
		wg.Wait()

		if p := testWorkspacePath(convID); p != proj {
			t.Fatalf("第 %d 轮:登记应为 %q,实际 %q(懒创建覆盖了显式登记)", i, proj, p)
		}
		got, err := workspaceFor(convID)
		if err != nil {
			t.Fatal(err)
		}
		if got != proj {
			t.Fatalf("第 %d 轮:workspaceFor = %q, want %q", i, got, proj)
		}
	}
}
