package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestRunCompactOneShot 一次调用产出自由纪要:断言只调一次、关思考参数下发、
// 摘要文本原样返回(不是 JSON)、覆盖的段数正确。
func TestRunCompactOneShot(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	summaryText := "## 目标\n修好压缩\n\n## 硬性约束\n> 不要动 prompts/base 段\n\n## 待办\n- 跑 e2e"
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		resp := map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{"content": summaryText},
			}},
			"usage": map[string]any{"prompt_tokens": 900, "completion_tokens": 120},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"deepseek-flash"},
		DefaultModel: "deepseek-flash",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	var msgs []map[string]any
	// 内容足够长,瘦身后仍超过 compactDigestDirectMaxTokens,必须真的调模型
	long := strings.Repeat("这是一段必须逐字保留的长需求描述。", 400)
	for i := 0; i < 4; i++ {
		msgs = append(msgs,
			map[string]any{"role": "user", "content": long},
			map[string]any{"role": "assistant", "content": strings.Repeat("回复内容 ", 300)})
	}
	var logs []string
	summary, segs, _, err := app.runCompactOneShot(context.Background(), compactRunOptions{
		ConvId: "oneshot-1", Messages: &msgs, BaseURL: srv.URL, APIKey: "k",
		CurrentModel: "deepseek-flash",
		OnProgress:   func(p compactProgress) { logs = append(logs, p.Text+p.Log) },
	})
	if err != nil {
		t.Fatalf("runCompactOneShot: %v", err)
	}
	if strings.TrimSpace(summary) != summaryText {
		t.Errorf("摘要 = %q, want %q", summary, summaryText)
	}
	if len(segs) == 0 {
		t.Error("应返回被压缩的段")
	}
	if len(bodies) != 1 {
		t.Fatalf("模型调用次数 = %d, want 1", len(bodies))
	}
	if _, ok := bodies[0]["thinking"]; !ok {
		b, _ := json.Marshal(bodies[0])
		t.Errorf("请求体未下发关思考参数: %s", b)
	}
	if _, hasTools := bodies[0]["tools"]; hasTools {
		t.Error("oneshot 不应带 tools")
	}
	if _, hasMaxTokens := bodies[0]["max_tokens"]; hasMaxTokens {
		t.Error("oneshot 不应设 max_tokens 上限:摘要详略只由提示词决定")
	}
	if strings.Contains(systemText(bodies[0]), "字符以内") {
		t.Error("提示词不应再写死摘要字数上限")
	}
	if len(logs) < 2 {
		t.Errorf("进度日志应至少含请求与输出两行,实际 %v", logs)
	}
}

// systemText 从请求体里取 system 消息正文(断言提示词内容用)。
func systemText(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	for _, m := range msgs {
		if mm, ok := m.(map[string]any); ok && mm["role"] == "system" {
			s, _ := mm["content"].(string)
			return s
		}
	}
	return ""
}

// TestCompactArchiveIndex 压缩产物必须落 archive 并在摘要尾部给出回查索引:
// 摘要承载不了全部细节,原文被从 messages 里删掉后,索引里的绝对路径是模型唯一
// 的取回入口(read 允许工作区外路径)。
func TestCompactArchiveIndex(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{"content": "## 目标\n修好压缩"},
			}},
			"usage": map[string]any{"prompt_tokens": 800, "completion_tokens": 60},
		})
	}))
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"deepseek-flash"},
		DefaultModel: "deepseek-flash",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	var msgs []map[string]any
	for i := 0; i < 6; i++ {
		msgs = append(msgs,
			map[string]any{"role": "user", "content": "需求" + string(rune('A'+i)) + ":不要动 prompts/base 段"},
			map[string]any{"role": "assistant", "content": "回复" + string(rune('A'+i))})
	}
	summary, segs, _, err := app.runCompactAgent(context.Background(), compactRunOptions{
		ConvId: "arch-1", Messages: &msgs, BaseURL: srv.URL, APIKey: "k",
		CurrentModel: "deepseek-flash",
	})
	if err != nil {
		t.Fatalf("runCompactAgent: %v", err)
	}
	if !strings.Contains(summary, "[被压缩的原文存档]") {
		t.Fatalf("摘要尾部缺少回查索引:\n%s", summary)
	}
	root, err := compactRootDir("arch-1")
	if err != nil {
		t.Fatalf("compactRootDir: %v", err)
	}
	dir := filepath.Join(root, "archive")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("archive 目录不存在: %v", err)
	}
	mdCount := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		mdCount++
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil || len(data) == 0 {
			t.Errorf("段文件 %s 为空或不可读: %v", e.Name(), rerr)
		}
		// 索引里的路径必须真的存在,否则模型 read 会失败
		if !strings.Contains(summary, filepath.Join(dir, e.Name())) {
			t.Errorf("摘要索引未包含段文件路径: %s", e.Name())
		}
	}
	if mdCount != len(segs) {
		t.Errorf("archive 段文件数 = %d, want %d", mdCount, len(segs))
	}
}

// TestParseStateSnapshot 结构化快照:只取标签内的结论,标签外的推理过程丢弃;
// 没写标签时不判失败(整段当正文),标签大小写不敏感且允许未闭合。
func TestParseStateSnapshot(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		want   string
		tagged bool
	}{
		{"标准输出", "先想想。\n<state_snapshot>\n## 目标\n修好\n</state_snapshot>", "## 目标\n修好", true},
		{"大写标签", "<STATE_SNAPSHOT>## 目标\n修好</STATE_SNAPSHOT>", "## 目标\n修好", true},
		{"未闭合", "推理\n<state_snapshot>\n## 目标\n修好", "## 目标\n修好", true},
		{"无标签", "## 目标\n修好", "## 目标\n修好", false},
		{"标签外内容丢弃", "a\n<state_snapshot>b</state_snapshot>\nc", "b", true},
	}
	for _, c := range cases {
		got, tagged := parseStateSnapshot(c.raw)
		if got != c.want || tagged != c.tagged {
			t.Errorf("%s: parseStateSnapshot = (%q, %v), want (%q, %v)", c.name, got, tagged, c.want, c.tagged)
		}
	}
}

// TestRunCompactOneShotShortCircuits 瘦身后足够小时跳过模型调用:
// 产出确定性瘦身文本(工具结果只留指针),过程日志说明是 0 调用路径。
func TestRunCompactOneShotShortCircuits(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	called := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "不该被调用"}}},
		})
	}))
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"deepseek-flash"}, DefaultModel: "deepseek-flash",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	var msgs []map[string]any
	mkCall := func() agent.ToolCall {
		tc := agent.ToolCall{ID: "c1", Type: "function"}
		tc.Function.Name = "read"
		tc.Function.Arguments = `{"path":"a.go","start_line":1}`
		return tc
	}
	for i := 0; i < 4; i++ {
		msgs = append(msgs,
			map[string]any{"role": "user", "content": "需求" + string(rune('A'+i))},
			map[string]any{"role": "assistant", "content": "", "tool_calls": []agent.ToolCall{mkCall()}},
			map[string]any{"role": "tool", "tool_call_id": "c1", "content": strings.Repeat("大段文件内容 ", 500)})
	}
	var logs []string
	summary, segs, _, err := app.runCompactOneShot(context.Background(), compactRunOptions{
		ConvId: "short-1", Messages: &msgs, BaseURL: srv.URL, APIKey: "k",
		CurrentModel: "deepseek-flash",
		OnProgress:   func(p compactProgress) { logs = append(logs, p.Text+p.Log) },
	})
	if err != nil {
		t.Fatalf("runCompactOneShot: %v", err)
	}
	if called != 0 {
		t.Errorf("瘦身后足够小,不应调用模型,实际调用 %d 次", called)
	}
	if len(segs) == 0 {
		t.Fatal("应返回被压缩的段")
	}
	// 工具调用压成一行:保留白名单参数,丢掉无关字段
	if !strings.Contains(summary, "read({path=a.go, start_line=1})") {
		t.Errorf("工具调用未压成一行:\n%s", summary)
	}
	// 工具结果正文不进摘要,只留首行线索 + 存档路径(段 ID)
	if strings.Contains(summary, strings.Repeat("大段文件内容 ", 100)) {
		t.Error("工具结果正文不应进入瘦身文本")
	}
	if !strings.Contains(summary, "archive/") {
		t.Error("工具结果应指向存档路径")
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "0 模型调用") {
		t.Errorf("过程日志应说明这是 0 调用路径,实际 %v", logs)
	}
}

// TestRunCompactOneShotTooLarge 原文超过窗口时返回 errCompactTooLarge,让调用方降级。
func TestRunCompactOneShotTooLarge(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if err := app.SaveConfig(Settings{
		APIServer: "http://127.0.0.1:1", Models: []string{"tiny"}, DefaultModel: "tiny",
		ModelContexts: map[string]ModelContext{"tiny": {Input: 1024}},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	var msgs []map[string]any
	for i := 0; i < 6; i++ {
		msgs = append(msgs,
			map[string]any{"role": "user", "content": strings.Repeat("很长的原文内容 ", 120)},
			map[string]any{"role": "assistant", "content": strings.Repeat("很长的回复 ", 120)})
	}
	_, _, _, err := app.runCompactOneShot(context.Background(), compactRunOptions{
		ConvId: "oneshot-big", Messages: &msgs, BaseURL: "http://127.0.0.1:1",
		APIKey: "k", CurrentModel: "tiny",
	})
	if err == nil || !strings.Contains(err.Error(), "超出单次摘要窗口") {
		t.Errorf("err = %v, want errCompactTooLarge", err)
	}
}
