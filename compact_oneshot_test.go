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
	for i := 0; i < 4; i++ {
		msgs = append(msgs,
			map[string]any{"role": "user", "content": "需求" + string(rune('A'+i)) + ":不要动 prompts/base 段"},
			map[string]any{"role": "assistant", "content": "回复" + string(rune('A'+i))})
	}
	var logs []string
	summary, segs, err := app.runCompactOneShot(context.Background(), compactRunOptions{
		ConvId: "oneshot-1", Messages: &msgs, BaseURL: srv.URL, APIKey: "k",
		CurrentModel: "deepseek-flash",
		OnProgress: func(p compactProgress) { logs = append(logs, p.Text+p.Log) },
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
	summary, segs, err := app.runCompactAgent(context.Background(), compactRunOptions{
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

// TestRunCompactOneShotTooLarge 原文超过窗口时返回 compactTooLarge,让调用方降级。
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
	_, _, err := app.runCompactOneShot(context.Background(), compactRunOptions{
		ConvId: "oneshot-big", Messages: &msgs, BaseURL: "http://127.0.0.1:1",
		APIKey: "k", CurrentModel: "tiny",
	})
	if err == nil || !strings.Contains(err.Error(), "超出单次摘要窗口") {
		t.Errorf("err = %v, want compactTooLarge", err)
	}
}
