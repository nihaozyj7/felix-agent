package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

/* 轮末压缩的用例固定住三条行为不变式:
 *   1. 开关关闭 → 什么都不做(返回空,历史原样保留)
 *   2. 纯问答轮次机械追加,不调模型;旧摘要的字节不被改写
 *   3. 任何失败都返回空串(前端据此不写回覆盖进度) */

// roundCompactServer mock 摘要服务:记录收到的请求体,按设定的内容回复。
func roundCompactServer(t *testing.T, content string, status int) (*httptest.Server, func() (string, int)) {
	t.Helper()
	var mu sync.Mutex
	var body string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = string(raw)
		calls++
		mu.Unlock()
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, content)
	}))
	t.Cleanup(srv.Close)
	return srv, func() (string, int) {
		mu.Lock()
		defer mu.Unlock()
		return body, calls
	}
}

// roundCompactApp 构造开启了轮末压缩的 App(mock 服务作为模型端点)。
func roundCompactApp(t *testing.T, baseURL string) *App {
	t.Helper()
	isolateAppData(t)
	a := &App{}
	cfg := defaultSettings()
	cfg.RoundCompact = true
	cfg.APIServer = baseURL
	cfg.APIKey = "k"
	cfg.TitleModel = "summary-model"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	return a
}

// 开关关闭:不调模型、不返回摘要(前端因此不会写回覆盖进度)。
func TestCompactRoundDisabledByDefault(t *testing.T) {
	isolateAppData(t)
	srv, calls := roundCompactServer(t, "不该被调用", http.StatusOK)
	a := &App{}
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.TitleModel = "summary-model"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := a.CompactRound("ct-off", "", "【本轮用户需求】\n你好", 3); got != "" {
		t.Errorf("开关关闭时不应生成摘要, got %q", got)
	}
	if _, n := calls(); n != 0 {
		t.Errorf("开关关闭时不应调用模型, calls = %d", n)
	}
}

// 纯问答轮次:机械追加,保留旧摘要原文,不调模型。
func TestCompactRoundManualAppendKeepsOldSummary(t *testing.T) {
	srv, calls := roundCompactServer(t, "不该被调用", http.StatusOK)
	a := roundCompactApp(t, srv.URL)
	prev := "- 需求:只改前端样式"
	round := "【本轮用户需求】\n顺便把按钮改成蓝色\n\n【本轮工具调用】无(纯问答轮次)\n\n【本轮助手结论】\n已改成蓝色"

	got := a.CompactRound("ct-manual", prev, round, 0)
	if _, n := calls(); n != 0 {
		t.Errorf("纯问答轮次不应调用模型, calls = %d", n)
	}
	if !strings.Contains(got, prev) {
		t.Errorf("旧摘要条目必须原样保留, got %q", got)
	}
	if !strings.Contains(got, manualRoundHeader) {
		t.Errorf("缺少机械追加的落点标题, got %q", got)
	}
	if !strings.Contains(got, "已改成蓝色") {
		t.Errorf("本轮结论未进入摘要, got %q", got)
	}
	// 一行一条:追加的条目不能带换行
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "- ") && strings.Contains(line, "\n") {
			t.Errorf("追加条目应压成一行: %q", line)
		}
	}

	// 第二次追加:同一小标题不重复出现
	got2 := a.CompactRound("ct-manual", got, round, 0)
	if n := strings.Count(got2, manualRoundHeader); n != 1 {
		t.Errorf("机械追加的小标题应只出现一次, got %d", n)
	}
}

// 机械追加没有压缩能力:拼接后超出摘要上限时必须放弃本轮(返回空),而不是让摘要无限膨胀。
func TestCompactRoundManualOverflowReturnsEmpty(t *testing.T) {
	srv, lines := roundCompactServer(t, "不该被调用", http.StatusOK)
	a := roundCompactApp(t, srv.URL)
	prev := strings.Repeat("旧", summaryRollupChars)
	if got := a.CompactRound("ct-overflow", prev, "【本轮用户需求】\n再加一条", 0); got != "" {
		t.Errorf("超上限应返回空(交回不压缩), got %d 字符", len([]rune(got)))
	}
	if _, n := lines(); n != 0 {
		t.Errorf("超上限时不应调用模型, calls = %d", n)
	}
}

// 有工具调用的轮次走模型;上游失败 → 返回空(前端不写回覆盖进度,历史照旧保留)。
func TestCompactRoundModelFailureReturnsEmpty(t *testing.T) {
	srv, _ := roundCompactServer(t, "", http.StatusInternalServerError)
	a := roundCompactApp(t, srv.URL)
	if got := a.CompactRound("ct-fail", "- 旧条目", "【本轮工具调用】共 2 次\n- read: x [ok]", 2); got != "" {
		t.Errorf("模型失败时必须返回空串, got %q", got)
	}
}

// 有工具调用的轮次:模型返回的摘要原样采用,且旧摘要与本轮记录都进了模型输入。
func TestCompactRoundModelMergesPreviousAndRound(t *testing.T) {
	srv, reqBody := roundCompactServer(t, "- 需求:只改前端样式\n- 已完成:按钮改蓝", http.StatusOK)
	a := roundCompactApp(t, srv.URL)
	got := a.CompactRound("ct-model", "- 旧条目:只改前端样式", "【本轮工具调用】共 1 次\n- edit: App.vue [ok]", 1)
	if got != "- 需求:只改前端样式\n- 已完成:按钮改蓝" {
		t.Fatalf("摘要应原样采用模型输出, got %q", got)
	}
	body, n := reqBody()
	if n != 1 {
		t.Fatalf("应调用一次模型, calls = %d", n)
	}
	// 行为不变式(不绑定措辞):旧摘要与本轮记录都必须出现在摘要输入里
	if !strings.Contains(body, "旧条目:只改前端样式") {
		t.Error("旧摘要未进入摘要输入")
	}
	if !strings.Contains(body, "edit: App.vue") {
		t.Error("本轮工具记录未进入摘要输入")
	}
	if strings.Contains(body, "旧条目:只改前端样式\n- 旧条目:只改前端样式") {
		t.Error("摘要输入不应重复同一段旧摘要")
	}
}

// 空记录:不压缩、不调模型(续跑同一个气泡时前端可能传来空记录)。
func TestCompactRoundEmptyDigest(t *testing.T) {
	srv, calls := roundCompactServer(t, "不该被调用", http.StatusOK)
	a := roundCompactApp(t, srv.URL)
	if got := a.CompactRound("ct-empty", "- 旧条目", "   ", 0); got != "" {
		t.Errorf("空记录不应产生摘要, got %q", got)
	}
	if _, n := calls(); n != 0 {
		t.Errorf("空记录不应调用模型, calls = %d", n)
	}
}
