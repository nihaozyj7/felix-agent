package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestGenerateSuggestionsRequestShape 校验后续推荐请求的形状:
// 走当前对话模型、请求体带关闭思考参数、提示词里是截取后的短文本。
func TestGenerateSuggestionsRequestShape(t *testing.T) {
	isolateAppData(t)

	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		gotBody = string(data)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"items\":[\"继续修\",\"跑一下测试\",\"给我看下 diff\"]}"}}]}`))
	}))
	defer srv.Close()

	a := &App{}
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.Models = []string{"qwen3-max"}
	cfg.DefaultModel = "qwen3-max"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	longUser := strings.Repeat("前", 80) + strings.Repeat("后", 80)
	longReply := strings.Repeat("回", 900)
	res := a.GenerateSuggestions(SuggestInput{
		Model:        "qwen3-max",
		UserMessages: []string{longUser, "第二条提问"},
		LastReply:    longReply,
	})
	if res.Error != "" || len(res.Items) != 3 {
		t.Fatalf("res=%+v", res)
	}

	var body struct {
		Model    string           `json:"model"`
		Stream   bool             `json:"stream"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(gotBody), &body); err != nil {
		t.Fatalf("请求体解析失败:%v body=%s", err, gotBody)
	}
	if body.Model != "qwen3-max" {
		t.Errorf("模型 = %q,期望当前对话模型", body.Model)
	}
	if body.Stream {
		t.Error("推荐请求应为非流式")
	}
	if len(body.Messages) == 0 {
		t.Fatalf("messages 为空:%s", gotBody)
	}
	// qwen3 家族:关闭思考 = enable_thinking:false
	if !strings.Contains(gotBody, `"enable_thinking":false`) {
		t.Errorf("请求体应关闭思考,实际 %s", gotBody)
	}

	prompt, _ := body.Messages[0]["content"].(string)
	// 用户长提问:前 30 + 后 30,中间省略
	if !strings.Contains(prompt, strings.Repeat("前", 30)+"…"+strings.Repeat("后", 30)) {
		t.Errorf("长提问未按前/后 30 字截取:%s", prompt)
	}
	if strings.Contains(prompt, strings.Repeat("前", 31)) {
		t.Errorf("提问保留超过 30 字:%s", prompt)
	}
	// 最后回复:只保留末尾 500 字
	if !strings.Contains(prompt, strings.Repeat("回", 500)) {
		t.Error("最后回复未按末尾 500 字截取")
	}
	if strings.Contains(prompt, strings.Repeat("回", 501)) {
		t.Error("最后回复保留超过 500 字")
	}
}

// TestGenerateSuggestionsParse 校验两种返回格式都能解析成短句,且过滤空行与超长段落。
func TestGenerateSuggestionsParse(t *testing.T) {
	jsonItems := "```json\n{\"items\":[\"1. 继续\",\"\\\"跑测试\\\"\",\"\",\"" + strings.Repeat("长", 80) + "\",\"继续\"]}\n```"
	got := parseSuggestions(jsonItems, 3)
	if len(got) != 2 || got[0] != "继续" || got[1] != "跑测试" {
		t.Fatalf("JSON 解析 = %v", got)
	}

	byLines := "先说结论\n2、帮我改一下\n\n- 再来一次"
	got = parseSuggestions(byLines, 3)
	if len(got) != 3 || got[0] != "先说结论" || got[1] != "帮我改一下" || got[2] != "再来一次" {
		t.Fatalf("按行解析 = %v", got)
	}

	// 超过上限只取前几条
	if got := parseSuggestions("a\nb\nc\nd", 3); len(got) != 3 {
		t.Fatalf("上限未生效:%v", got)
	}
}

// TestGenerateSuggestionsTimeout 推荐请求有独立的短超时:推荐晚到就没有价值,
// 不能长期占用上游并发(回归:原先用 context.Background(),只能等 HTTP 客户端 120s)。
func TestGenerateSuggestionsTimeout(t *testing.T) {
	isolateAppData(t)
	cancelSuggestions()
	old := suggestTimeout
	suggestTimeout = 80 * time.Millisecond
	defer func() {
		suggestTimeout = old
		cancelSuggestions()
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond) // 模拟慢推荐
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"items\":[\"继续\"]}"}}]}`)
	}))
	defer srv.Close()

	a := newTestApp(t)
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.Models = []string{"m"}
	cfg.DefaultModel = "m"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	res := a.GenerateSuggestions(SuggestInput{Model: "m", LastReply: "x"})
	elapsed := time.Since(start)
	if res.Error == "" {
		t.Fatalf("超过专用超时后应返回错误, res=%+v", res)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("推荐超时未生效: 耗时 %v, suggestTimeout=80ms", elapsed)
	}
}

// TestCancelSuggestionsInFlight 停止生成/新消息时取消正在跑推荐请求:
// 请求应立刻返回,而不是等上游把结果算完。
func TestCancelSuggestionsInFlight(t *testing.T) {
	isolateAppData(t)
	cancelSuggestions()
	old := suggestTimeout
	suggestTimeout = 5 * time.Second
	defer func() {
		suggestTimeout = old
		cancelSuggestions()
	}()

	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		// 客户端取消或服务关闭时放行;单靠 r.Context() 在部分连接状态下感知不到
		// 客户端断开,这里用 release 兜住,避免 httptest.Server.Close 卡住。
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release) // 先于 srv.Close 执行,放行阻塞的 handler

	a := newTestApp(t)
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.Models = []string{"m"}
	cfg.DefaultModel = "m"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	done := make(chan SuggestResult, 1)
	go func() { done <- a.GenerateSuggestions(SuggestInput{Model: "m", LastReply: "x"}) }()
	select {
	case <-arrived:
	case <-time.After(2 * time.Second):
		t.Fatal("推荐请求未到达 mock 服务")
	}
	cancelSuggestions()
	select {
	case res := <-done:
		if res.Error == "" {
			t.Fatalf("取消后应返回错误, res=%+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后推荐请求未及时返回")
	}
}

// TestStartStreamCancelsSuggestions 新消息发出(StartStream)时取消上一轮推荐。
func TestStartStreamCancelsSuggestions(t *testing.T) {
	isolateAppData(t)
	cancelSuggestions()
	old := suggestTimeout
	suggestTimeout = 5 * time.Second
	defer func() {
		suggestTimeout = old
		cancelSuggestions()
	}()

	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	a := newTestApp(t)
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.Models = []string{"m"}
	cfg.DefaultModel = "m"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var events []StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}

	done := make(chan SuggestResult, 1)
	go func() { done <- a.GenerateSuggestions(SuggestInput{Model: "m", LastReply: "x"}) }()
	select {
	case <-arrived:
	case <-time.After(2 * time.Second):
		t.Fatal("推荐请求未到达 mock 服务")
	}

	// 清掉密钥:StartStream 会先取消推荐、随后因未配置密钥发 error 事件返回,
	// 不会进入引擎(本用例只验证取消联动)。
	cfg.APIKey = ""
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a.StartStream(StreamRequest{Prompt: "下一问", ConvId: "c", RequestId: "r"})

	select {
	case res := <-done:
		if res.Error == "" {
			t.Fatalf("新消息发出后推荐应被取消, res=%+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StartStream 未取消正在跑的推荐请求")
	}
}

// TestGenerateSuggestionsDisabled 校验开关关闭时直接返回空(不发请求)。
func TestGenerateSuggestionsDisabled(t *testing.T) {
	isolateAppData(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a := &App{}
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.Models = []string{"m"}
	cfg.FollowupSuggest = false
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if res := a.GenerateSuggestions(SuggestInput{LastReply: "x"}); len(res.Items) != 0 {
		t.Fatalf("关闭后不应有推荐:%+v", res)
	}
	if called {
		t.Fatal("关闭后不应发起模型请求")
	}
}
