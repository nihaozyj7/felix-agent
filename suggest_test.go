package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
