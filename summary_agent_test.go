package main

import (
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
)

/* 摘要子 agent 的协议不变式:
 *   1. 模型返回 tool_calls → 执行只读工具 → 结果回填后继续请求,直到模型给出正文
 *   2. 白名单外的工具一律拒绝(后台任务不能弹确认条,也不能写文件)
 *   3. 轮数用尽时下发 tool_choice=none,强制模型给答案 */

// summaryAgentServer 按顺序返回原始响应体(第 N 次请求用第 N 个;用完重复最后一个),
// 并记录每次请求体。
func summaryAgentServer(t *testing.T, replies ...string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		idx := len(bodies) - 1
		mu.Unlock()
		if len(replies) == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if idx >= len(replies) {
			idx = len(replies) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, replies[idx])
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, len(bodies))
		copy(out, bodies)
		return out
	}
}

// summaryToolCallReply 构造「模型发起一次工具调用」的响应体。
func summaryToolCallReply(name, args string) string {
	return fmt.Sprintf(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, name, args)
}

// summaryTextReply 构造「模型输出正文」的响应体。
func summaryTextReply(text string) string {
	raw, _ := json.Marshal(text)
	return fmt.Sprintf(`{"choices":[{"message":{"content":%s}}]}`, raw)
}

// 工具调用往返:模型先 ls 看工作区,拿到结果后再输出摘要。
func TestSummaryAgentRunsReadOnlyToolThenAnswers(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "note.md"), []byte("# 说明"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, bodies := summaryAgentServer(t,
		summaryToolCallReply("ls", `{"path":"."}`),
		summaryTextReply("- 已完成:看了工作区"),
	)
	a := &App{}
	got, rounds, err := a.runSummaryAgent(context.Background(), "sa-1", ws, srv.URL, "k", "m", "", "【本轮用户需求】\n看看目录")
	if err != nil {
		t.Fatalf("摘要子 agent 失败: %v", err)
	}
	if got != "- 已完成:看了工作区" {
		t.Errorf("应原样采用模型正文, got %q", got)
	}
	if rounds != 1 {
		t.Errorf("工具调用轮数应为 1, got %d", rounds)
	}
	bs := bodies()
	if len(bs) != 2 {
		t.Fatalf("应为 1 次工具调用 + 1 次出答案共 2 次请求, got %d", len(bs))
	}
	// 第二次请求必须带着 tool 结果回填,否则模型看不到文件清单
	if !strings.Contains(bs[1], `"role":"tool"`) {
		t.Error("工具结果未回填给模型")
	}
	if !strings.Contains(bs[1], "note.md") {
		t.Error("ls 结果里应包含工作区文件(说明工具真的执行了)")
	}
	// 第一次请求必须带上工具清单与已有摘要/本轮记录
	if !strings.Contains(bs[0], `"tools"`) {
		t.Error("首次请求应下发工具 schema")
	}
	if !strings.Contains(bs[0], "看看目录") {
		t.Error("本轮记录未进入摘要输入")
	}
}

// 白名单外的工具(写操作)被拒:结果回填一条「不可用」,且不真的执行。
func TestSummaryAgentRejectsNonWhitelistedTool(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	target := filepath.Join(ws, "written.txt")
	srv, bodies := summaryAgentServer(t,
		summaryToolCallReply("write", fmt.Sprintf(`{"path":%q,"content":"x"}`, target)),
		summaryTextReply("- 未确认:无法写文件"),
	)
	a := &App{}
	if _, _, err := a.runSummaryAgent(context.Background(), "sa-2", ws, srv.URL, "k", "m", "", "记录"); err != nil {
		t.Fatalf("摘要子 agent 失败: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Error("白名单外的写工具不该被执行")
	}
	bs := bodies()
	if len(bs) < 2 || !strings.Contains(bs[1], "不可用") {
		t.Error("拒绝理由应回填给模型")
	}
}

// 轮数用尽:最后一轮必须下发 tool_choice=none 强制出正文。
func TestSummaryAgentForcesAnswerOnLastRound(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	srv, bodies := summaryAgentServer(t,
		summaryToolCallReply("ls", `{"path":"."}`),
		summaryTextReply("- 已完成:结论"),
	)
	a := &App{}
	got, _, err := a.runSummaryAgent(context.Background(), "sa-3", ws, srv.URL, "k", "m", "", "记录")
	if err != nil || got == "" {
		t.Fatalf("应拿到摘要, got %q err %v", got, err)
	}
	bs := bodies()
	if len(bs) != 2 {
		t.Fatalf("请求次数应为 2, got %d", len(bs))
	}
	if strings.Contains(bs[0], `"tool_choice"`) {
		t.Error("首轮不应禁用工具")
	}
}

// 上游失败/空正文:返回错误,调用方据此不写回。
func TestSummaryAgentUpstreamFailure(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	srv, _ := summaryAgentServer(t, `{"choices":[]}`)
	a := &App{}
	if got, _, err := a.runSummaryAgent(context.Background(), "sa-4", ws, srv.URL, "k", "m", "", "记录"); err == nil || got != "" {
		t.Errorf("空 choices 应返回错误, got %q err %v", got, err)
	}
}

// 摘要被 max_tokens 截断(finish_reason=length)不算成功:截断通常砍在末尾,
// 正好是「近期重要信息 / 待办断点」,写回等于让后续所有轮次带着一份残缺摘要。
func TestSummaryAgentRejectsTruncatedReply(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	srv, _ := summaryAgentServer(t, `{"choices":[{"finish_reason":"length","message":{"content":"半截摘要"}}]}`)
	a := &App{}
	got, _, err := a.runSummaryAgent(context.Background(), "sa-trunc", ws, srv.URL, "k", "m", "", "记录")
	if err == nil || got != "" {
		t.Errorf("finish_reason=length 应返回错误且无摘要, got %q err %v", got, err)
	}
}

// 摘要模型不支持工具调用(上游 400):降级为一次无工具调用,而不是永久失败
// (那种情况下用户看到的是「开关开着,摘要却从没更新过」)。
func TestSummaryAgentFallsBackWithoutTools(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"tools is not supported by this model"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, summaryTextReply("- 已完成:无工具降级"))
	}))
	t.Cleanup(srv.Close)
	a := &App{}
	got, _, err := a.runSummaryAgent(context.Background(), "sa-tools", ws, srv.URL, "k", "m", "", "记录")
	if err != nil || got != "- 已完成:无工具降级" {
		t.Fatalf("带 tools 失败后应降级重试并拿到摘要, got %q err %v", got, err)
	}
	mu.Lock()
	bs := append([]string{}, bodies...)
	mu.Unlock()
	if len(bs) != 2 {
		t.Fatalf("应为 1 次失败 + 1 次降级重试共 2 次请求, got %d", len(bs))
	}
	if strings.Contains(bs[1], `"tools"`) {
		t.Error("降级重试不应再下发 tools")
	}
}

// 工具清单只含白名单内的只读工具。
func TestSummaryToolSchemasWhitelist(t *testing.T) {
	names := map[string]bool{}
	for _, s := range summaryToolSchemas("m") {
		fn, _ := s["function"].(map[string]any)
		if name, _ := fn["name"].(string); name != "" {
			names[name] = true
		}
	}
	for _, want := range summaryAgentTools {
		if !names[want] {
			t.Errorf("缺少白名单工具 %s", want)
		}
	}
	for _, banned := range []string{"write", "edit", "read_many", "show_files"} {
		if names[banned] {
			t.Errorf("不应包含工具 %s", banned)
		}
	}
	if len(names) != len(summaryAgentTools) {
		t.Errorf("工具数量应等于白名单长度, got %d", len(names))
	}
}
