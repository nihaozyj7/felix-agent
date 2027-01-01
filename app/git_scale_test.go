package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 影子仓库规模熔断 ================= */

// TestShadowRepoScaleCircuitBreakerFiles 文件数超限:不建仓、不提交,对话快照照常保存
func TestShadowRepoScaleCircuitBreakerFiles(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-files"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	// 调小阈值,避免真的造两万个文件
	oldFiles, oldBytes := shadowRepoMaxFiles, shadowRepoMaxFileBytes
	shadowRepoMaxFiles, shadowRepoMaxFileBytes = 3, int64(1<<20)
	defer func() { shadowRepoMaxFiles, shadowRepoMaxFileBytes = oldFiles, oldBytes }()

	for i := 0; i < 5; i++ {
		name := filepath.Join(ws, fmt.Sprintf("f%d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[{"role":"user","content":"hi"}]`))
	if !r.Ok {
		t.Fatalf("熔断应视为成功(不报错): %+v", r)
	}
	if r.Committed {
		t.Fatalf("熔断后不应产生提交: %+v", r)
	}
	if !strings.Contains(r.Message, "超出内置版本管理上限") {
		t.Fatalf("熔断提示缺失: %q", r.Message)
	}
	// 对话快照必须照常落盘(熔断只管版本快照)
	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatalf("熔断不应影响对话快照: %v", err)
	}
	// 不创建仓库目录
	gitDir, err := gitDirFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gitDir); !os.IsNotExist(err) {
		t.Fatalf("熔断后不应创建 git 目录: %v", err)
	}
	if reason := shadowRepoDisabledReason(conv); reason == "" {
		t.Fatal("熔断标记未写入")
	}

	// 标记生效:删掉多余文件后仍不建仓、不提交(复核间隔内不重新探测;
	// 复核到期后即可恢复,见 TestShadowRepoScaleRecovers)
	for i := 1; i < 5; i++ {
		_ = os.Remove(filepath.Join(ws, fmt.Sprintf("f%d.txt", i)))
	}
	r2 := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[{"role":"user","content":"hi2"}]`))
	if r2.Committed {
		t.Fatalf("熔断标记应持续生效: %+v", r2)
	}
	if _, err := os.Stat(gitDir); !os.IsNotExist(err) {
		t.Fatalf("熔断标记生效时不应创建 git 目录: %v", err)
	}
}

// TestShadowRepoScaleCircuitBreakerFileSize 单文件超限同样熔断
func TestShadowRepoScaleCircuitBreakerFileSize(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-bytes"
	ws := a.CreateWorkspace(conv)

	oldFiles, oldBytes := shadowRepoMaxFiles, shadowRepoMaxFileBytes
	shadowRepoMaxFiles, shadowRepoMaxFileBytes = 20000, 16
	defer func() { shadowRepoMaxFiles, shadowRepoMaxFileBytes = oldFiles, oldBytes }()

	if err := os.WriteFile(filepath.Join(ws, "big.bin"), make([]byte, 64), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if r.Committed || !strings.Contains(r.Message, "超出内置版本管理上限") {
		t.Fatalf("单文件超限应熔断: %+v", r)
	}
	if !strings.Contains(r.Message, "B)") && !strings.Contains(r.Message, "KB)") {
		t.Fatalf("提示应包含体积: %q", r.Message)
	}
}

// TestShadowRepoScaleWithinLimit 未超限时正常建仓提交
func TestShadowRepoScaleWithinLimit(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-ok"
	ws := a.CreateWorkspace(conv)

	oldFiles, oldBytes := shadowRepoMaxFiles, shadowRepoMaxFileBytes
	shadowRepoMaxFiles, shadowRepoMaxFileBytes = 20000, int64(1<<20)
	defer func() { shadowRepoMaxFiles, shadowRepoMaxFileBytes = oldFiles, oldBytes }()

	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("未超限应正常提交: %+v", r)
	}
	if reason := shadowRepoDisabledReason(conv); reason != "" {
		t.Fatalf("未超限不应熔断: %q", reason)
	}
}

// TestHumanBytes 体积格式化的档位
func TestHumanBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{512, "512B"},
		{2048, "2.0KB"},
		{3 << 20, "3.0MB"},
		{2 << 30, "2.0GB"},
	}
	for _, c := range cases {
		if got := humanBytes(c.in); got != c.want {
			t.Errorf("humanBytes(%d)=%q want %q", c.in, got, c.want)
		}
	}
}

// TestShadowRepoScaleIgnoresGitignored 用户 .gitignore 排除掉的大文件/目录
// 不计入熔断口径:用户已经治理过工作区,不该被误判成「超大项目」
func TestShadowRepoScaleIgnoresGitignored(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-ignored"
	ws := a.CreateWorkspace(conv)

	if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("work/\nbig.bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		name := filepath.Join(ws, "work", fmt.Sprintf("%d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "big.bin"), make([]byte, 64), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "small.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldFiles, oldBytes := shadowRepoMaxFiles, shadowRepoMaxFileBytes
	shadowRepoMaxFiles, shadowRepoMaxFileBytes = 3, int64(16)
	defer func() { shadowRepoMaxFiles, shadowRepoMaxFileBytes = oldFiles, oldBytes }()

	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("被忽略的大文件不应触发熔断: %+v", r)
	}
	if reason := shadowRepoDisabledReason(conv); reason != "" {
		t.Fatalf("不应熔断: %q", reason)
	}
}

// TestShadowRepoScaleRecovers 熔断可恢复:复核到期后工作区回到限内即清除标记、恢复自动快照
func TestShadowRepoScaleRecovers(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-scale-recover"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	oldFiles, oldBytes := shadowRepoMaxFiles, shadowRepoMaxFileBytes
	shadowRepoMaxFiles, shadowRepoMaxFileBytes = 3, int64(1<<20)
	defer func() { shadowRepoMaxFiles, shadowRepoMaxFileBytes = oldFiles, oldBytes }()
	oldRecheck := shadowRepoScaleRecheck
	shadowRepoScaleRecheck = 0 // 立即到期,让每轮都走复核
	defer func() { shadowRepoScaleRecheck = oldRecheck }()

	for i := 0; i < 5; i++ {
		name := filepath.Join(ws, fmt.Sprintf("f%d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := a.CommitWorkspace(conv, "超限", "", json.RawMessage(`[]`))
	if !r.Ok || r.Committed || !strings.Contains(r.Message, "超出内置版本管理上限") {
		t.Fatalf("超限应熔断: %+v", r)
	}

	// 复核到期但仍超限:维持熔断
	r2 := a.CommitWorkspace(conv, "仍超限", "", json.RawMessage(`[]`))
	if r2.Committed || shadowRepoDisabledReason(conv) == "" {
		t.Fatalf("仍超限应维持熔断: %+v", r2)
	}

	// 工作区缩回限内:复核通过,清除标记并恢复自动快照
	for i := 1; i < 5; i++ {
		_ = os.Remove(filepath.Join(ws, fmt.Sprintf("f%d.txt", i)))
	}
	if err := os.WriteFile(filepath.Join(ws, "f0.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	r3 := a.CommitWorkspace(conv, "恢复", "", json.RawMessage(`[]`))
	if !r3.Committed {
		t.Fatalf("限内应恢复并提交: %+v", r3)
	}
	if shadowRepoDisabledReason(conv) != "" {
		t.Fatal("恢复后熔断标记应已清除")
	}
}
