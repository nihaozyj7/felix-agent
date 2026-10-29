package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 删除对话时一并清掉该对话的附件目录,其它对话的附件不受影响。
func TestDeleteWorkspaceClearsAttachments(t *testing.T) {
	isolateAppData(t)
	src := filepath.Join(t.TempDir(), "pic.png")
	if err := os.WriteFile(src, []byte("PNG"), 0o644); err != nil {
		t.Fatal(err)
	}
	mine, err := persistAttachment("conv-attach", src)
	if err != nil {
		t.Fatal(err)
	}
	other, err := persistAttachment("conv-keep", src)
	if err != nil {
		t.Fatal(err)
	}

	deleteWorkspaceNow("conv-attach")

	if fileExists(mine) {
		t.Fatalf("删除对话后附件仍存在: %q", mine)
	}
	if !fileExists(other) {
		t.Fatalf("误删了其它对话的附件: %q", other)
	}
}

// 删除对话:登记同步移除(前端立即可用),磁盘清理在后台完成。
func TestDeleteWorkspaceAsync(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-async"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("创建工作区失败")
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitDir, err := gitDirFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	// 手工创建(真实场景由首次自动提交创建),用于验证后台清理会连带删掉
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	a.DeleteWorkspace(conv)

	// 登记必须同步移除,否则期间新建对话可能复用到即将被删除的路径
	if got := testWorkspacePath(conv); got != "" {
		t.Fatalf("删除返回后登记应已移除, got %q", got)
	}

	// 磁盘清理在后台进行:轮询等待文件夹与 git 元数据目录消失
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, wsErr := os.Stat(ws)
		_, gitErr := os.Stat(gitDir)
		if os.IsNotExist(wsErr) && os.IsNotExist(gitErr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("后台清理未完成: wsErr=%v gitErr=%v", wsErr, gitErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 外部目录:只移除登记,绝不删除用户数据
	ext := t.TempDir()
	idx, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if err := idx.set("conv-async-ext", ext); err != nil {
		t.Fatal(err)
	}
	a.DeleteWorkspace("conv-async-ext")
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(ext); err != nil {
		t.Fatal("外部文件夹被误删")
	}
	if got := testWorkspacePath("conv-async-ext"); got != "" {
		t.Fatalf("外部目录登记应已移除, got %q", got)
	}
}
