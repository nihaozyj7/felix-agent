package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// 回归:带图用户消息的 content 是 vision 数组,压缩/摘要必须仍能取到其中的文字。
func TestCompactKeepsVisionUserText(t *testing.T) {
	msgs := []map[string]any{{
		"role": "user",
		"content": []map[string]any{
			{"type": "text", "text": "请分析这张图"},
			{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}},
		},
	}}
	if got := renderCompactSegment(msgs, 0, 0); !strings.Contains(got, "请分析这张图") {
		t.Fatalf("renderCompactSegment 丢了带图用户消息的文字: %q", got)
	}
	if got := digestMessage(msgs[0], "seg"); !strings.Contains(got, "请分析这张图") {
		t.Fatalf("digestMessage 丢了带图用户消息的文字: %q", got)
	}
	if got := contentOf(msgs[0]); !strings.Contains(got, "请分析这张图") {
		t.Fatalf("contentOf 丢了带图用户消息的文字: %q", got)
	}
	if got := firstMeaningfulLine(msgs, 0, 0); !strings.Contains(got, "请分析这张图") {
		t.Fatalf("firstMeaningfulLine 丢了带图用户消息的文字: %q", got)
	}
}

// 回归:ReadFrom 单锁原子取样,且环形缓冲回绕后绝对 offset 仍正确。
func TestBgOutputReadFromAcrossWrap(t *testing.T) {
	o := newBGOutput()
	big := strings.Repeat("a", bgBufMaxChars+10)
	if _, err := o.Write([]byte(big)); err != nil {
		t.Fatal(err)
	}
	// offset 0 指向的 10 个字符已被挤掉:返回当前保留的全部内容,新 offset 为绝对末尾
	got, off := o.ReadFrom(0)
	if len([]rune(got)) != bgBufMaxChars || off != bgBufMaxChars+10 {
		t.Fatalf("ReadFrom(0) len=%d off=%d,want len=%d off=%d", len([]rune(got)), off, bgBufMaxChars, bgBufMaxChars+10)
	}
	if _, err := o.Write([]byte("XYZ")); err != nil {
		t.Fatal(err)
	}
	got2, off2 := o.ReadFrom(off)
	if got2 != "XYZ" || off2 != off+3 {
		t.Fatalf("ReadFrom(off) = %q,%d,want XYZ,%d", got2, off2, off+3)
	}
}

// 回归:记忆文件读取失败必须上报(snapshotMemoryFiles 不能当成「原本不存在」)。
func TestSnapshotMemoryFilesReadErrorReported(t *testing.T) {
	ws := t.TempDir()
	// 用目录占位制造非 IsNotExist 的读取错误
	if err := os.MkdirAll(filepath.Join(ws, memoryVCSExcluded[0]), 0o755); err != nil {
		t.Skipf("建目录失败: %v", err)
	}
	if _, err := snapshotMemoryFiles(ws); err == nil {
		t.Fatal("读取记忆文件失败时应返回错误,否则回退会误删记忆文件")
	}
}

// 回归:HTML 预览不得经 Windows junction 读取工作区外文件。
func TestReadInlineHtmlRejectsJunctionEscape(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junction 仅 Windows")
	}
	isolateAppData(t)
	a := &App{}
	conv := "conv-html-junc"
	ws := a.CreateWorkspace(conv)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.js"), []byte(`var LEAK="TOPSECRET";`), 0o644); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(ws, "junc")
	if err := os.Symlink(outside, junc); err != nil {
		// 某些环境不允许建符号链接/junction,跳过
		t.Skipf("创建链接失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "page.html"), []byte(`<html><script src="junc/secret.js"></script></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	hr := a.ReadInlineHtml(conv, filepath.Join(ws, "page.html"))
	if strings.Contains(hr.Content, "TOPSECRET") {
		t.Fatalf("HTML 预览不应把工作区外文件经 junction 内联进来: %+v", hr)
	}
}

// 回归:finish_reason=length 且带 tool_calls 时也必须报输出预算耗尽错误,不能执行工具。
func TestLengthFinishWithToolCallsEmitsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	old := os.Getenv("APPDATA")
	_ = os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var events []StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}
	a.runAgent(StreamRequest{Prompt: "测试截断", ConvId: "test-conv-len-tool", RequestId: "req-len-tool", MaxOutputTokens: 100},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}},
		srv.URL, "k", "mock-model")
	mu.Lock()
	defer mu.Unlock()
	if pickEvent(events, "error") == nil {
		t.Fatalf("带 tool_calls 的 length 截断应发 error 事件, events=%v", events)
	}
	if pickEvent(events, "tool_result") != nil {
		t.Fatal("被截断的工具调用不应被执行(tool_result 不应出现)")
	}
}
