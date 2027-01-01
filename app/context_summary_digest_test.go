package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/agent"
	"felix/ctxlog"
)

// TestSummaryInputDigest 摘要输入超预算时保留头尾:开头是任务目标/约定,
// 结尾是最近进展/待办;旧实现只 truncate 头部,摘要常丢「下一步做什么」。
func TestSummaryInputDigest(t *testing.T) {
	short := "短对话"
	if got, kept := summaryInputDigest(short); got != short || kept != len([]rune(short)) {
		t.Fatalf("短输入不应改动: got=%q kept=%d", got, kept)
	}

	head := strings.Repeat("头", compactionInputHeadChars)
	tail := strings.Repeat("尾", compactionInputTailChars)
	text := head + "MIDDLE_UNIQUE_MARKER" + strings.Repeat("中", 50000) + tail
	got, kept := summaryInputDigest(text)
	if kept != compactionInputHeadChars+compactionInputTailChars {
		t.Fatalf("kept = %d, want %d", kept, compactionInputHeadChars+compactionInputTailChars)
	}
	if !strings.HasPrefix(got, strings.Repeat("头", 100)) {
		t.Error("应保留开头")
	}
	if !strings.HasSuffix(got, strings.Repeat("尾", 100)) {
		t.Error("应保留结尾")
	}
	if !strings.Contains(got, "中段已省略") {
		t.Error("中段应有省略标记")
	}
	if strings.Contains(got, "MIDDLE_UNIQUE_MARKER") {
		t.Error("中段内容应被省略")
	}
	if n := len([]rune(text)) - kept; !strings.Contains(got, fmt.Sprintf("%d", n)) {
		t.Errorf("省略标记应写明省略字符数 %d, got %q", n, got[:min(len(got), 200)])
	}
}

// TestBuildCompactionSummaryKeepsToolTail 摘要输入里较长的工具结果必须保留尾部:
// 命令失败与编译报错都在尾部,只留头部 800 字会让摘要丢掉「踩过的坑」。
func TestBuildCompactionSummaryKeepsToolTail(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())

	var mu sync.Mutex
	var prompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		if len(req.Messages) > 0 {
			prompt = req.Messages[len(req.Messages)-1].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"摘要"}}]}`)
	}))
	defer srv.Close()

	app := &App{}
	head := "命令:go test ./... (工作目录 D:\\proj)"
	tail := "FAIL: agent/loop_test.go:42: 期望 3 个 goroutine,实际 5 个"
	toolOut := head + "\n" + strings.Repeat("ok  felix/agent  0.4s\n", 2000) + tail
	if got := app.buildCompactionSummary(context.Background(), srv.URL, "k", "m", []map[string]any{
		{"role": "tool", "content": toolOut},
	}); got != "摘要" {
		t.Fatalf("摘要结果 = %q", got)
	}
	mu.Lock()
	sent := prompt
	mu.Unlock()
	if !strings.Contains(sent, head) {
		t.Error("prompt 应保留工具输出的开头(命令与参数)")
	}
	if !strings.Contains(sent, tail) {
		t.Error("prompt 应保留工具输出的结尾(失败结论)")
	}
	if !strings.Contains(sent, "省略") {
		t.Error("中段应有省略标记")
	}
}

// TestBuildCompactionSummaryKeepsTail 摘要请求实际发送的 prompt 里保留尾部内容,
// 并写入 compact_summary 埋点(记录 input/kept 字符数)。
func TestBuildCompactionSummaryKeepsTail(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	logDir := t.TempDir()
	ctxlog.SetDir(logDir)
	defer ctxlog.SetDir("")

	var mu sync.Mutex
	var prompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		if len(req.Messages) > 0 {
			prompt = req.Messages[len(req.Messages)-1].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"摘要"}}]}`)
	}))
	defer srv.Close()

	app := &App{}
	head := "任务目标:修复物理引擎接触滑动"
	tail := "最近进展:已定位到碰撞检测;下一步:修改 restitution 计算并在 60fps 下回归"
	big := head + strings.Repeat("过程输出", 20000) + tail
	ctx := context.WithValue(context.Background(), agent.ConvIdKey, "ct-digest")
	got := app.buildCompactionSummary(ctx, srv.URL, "k", "m", []map[string]any{
		{"role": "user", "content": big},
	})
	if got != "摘要" {
		t.Fatalf("摘要结果 = %q", got)
	}
	mu.Lock()
	sent := prompt
	mu.Unlock()
	if !strings.Contains(sent, head) {
		t.Error("prompt 应保留任务目标(头部)")
	}
	if !strings.Contains(sent, tail) {
		t.Error("prompt 应保留最近进展/下一步(尾部)")
	}
	if !strings.Contains(sent, "中段已省略") {
		t.Error("prompt 应有中段省略标记")
	}

	ctxlog.Flush(2 * time.Second)
	entries, _ := os.ReadDir(logDir)
	var rec map[string]any
	for _, e := range entries {
		f, err := os.Open(filepath.Join(logDir, e.Name()))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var r map[string]any
			if json.Unmarshal(sc.Bytes(), &r) == nil && r["kind"] == "compact_summary" {
				rec = r
			}
		}
		f.Close()
	}
	if rec == nil {
		t.Fatal("未写入 compact_summary 埋点")
	}
	input, _ := rec["inputChars"].(float64)
	kept, _ := rec["keptChars"].(float64)
	if wantInput := len([]rune("[用户] " + big)); int(input) != wantInput {
		t.Errorf("inputChars = %v, want %d", rec["inputChars"], wantInput)
	}
	if int(kept) != compactionInputHeadChars+compactionInputTailChars {
		t.Errorf("keptChars = %v, want %d", rec["keptChars"], compactionInputHeadChars+compactionInputTailChars)
	}
	if tr, _ := rec["truncated"].(bool); !tr {
		t.Error("truncated 应为 true")
	}
}
