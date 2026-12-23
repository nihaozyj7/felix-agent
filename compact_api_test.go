package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"felix/agent"
)

// segRelPattern 从 ls 输出里认出段文件。
var segRelPattern = regexp.MustCompile(`input/[0-9a-f]{8}\.md`)

// autoCompactLLM 一个「会自己完成压缩流程」的假模型:
// 首轮 ls input/ → 逐段 read → 全部读完后写 out/chapter.json。
// 它让测试不必预知段 ID(段 ID 是内容哈希)。
type autoCompactLLM struct {
	mu     sync.Mutex
	rounds int
	seen   [][]map[string]any // 每次请求的 messages
}

func (a *autoCompactLLM) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		a.rounds++
		a.seen = append(a.seen, body.Messages)
		a.mu.Unlock()

		var allSegs, readSegs []string
		for _, m := range body.Messages {
			role, _ := m["role"].(string)
			content, _ := m["content"].(string)
			switch role {
			case "tool":
				if strings.Contains(content, "input/") {
					for _, s := range segRelPattern.FindAllString(content, -1) {
						if !containsStr(allSegs, s) {
							allSegs = append(allSegs, s)
						}
					}
				}
			case "assistant":
				if arr, ok := m["tool_calls"].([]any); ok {
					for _, item := range arr {
						mm, ok := item.(map[string]any)
						if !ok {
							continue
						}
						fn, _ := mm["function"].(map[string]any)
						name, _ := fn["name"].(string)
						args, _ := fn["arguments"].(string)
						if name == "read" {
							if s := segRelPattern.FindString(args); s != "" && !containsStr(readSegs, s) {
								readSegs = append(readSegs, s)
							}
						}
					}
				}
			}
		}

		var msg map[string]any
		switch {
		case len(allSegs) == 0:
			msg = toolCallMsg("c-ls", "ls", `{"path":"input/"}`)
		case len(readSegs) < len(allSegs):
			next := ""
			for _, s := range allSegs {
				if !containsStr(readSegs, s) {
					next = s
					break
				}
			}
			b, _ := json.Marshal(map[string]any{"path": next})
			msg = toolCallMsg("c-read-"+next, "read", string(b))
		default:
			var ids []string
			for _, s := range allSegs {
				ids = append(ids, strings.TrimSuffix(strings.TrimPrefix(s, "input/"), ".md"))
			}
			chapter, _ := json.Marshal(map[string]any{
				"segments":    ids,
				"goal":        "手动压缩测试",
				"constraints": []compactItem{{Text: "不要动 README.md", Sources: []string{ids[0]}}},
				"completed":   []compactItem{{Text: "产物已生成", Sources: []string{ids[0]}}},
			})
			args, _ := json.Marshal(map[string]any{"path": "out/chapter.json", "content": string(chapter)})
			msg = toolCallMsg("c-write", "write", string(args))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": "stop"}},
		})
	}
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestCompressContextManual 手动压缩:复用同一引擎,返回摘要与覆盖条数。
func TestCompressContextManual(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	fake := &autoCompactLLM{}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"main-model"},
		DefaultModel: "main-model", TitleModel: "main-model",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// 内容要有足够体量:太短会命中确定性瘦身 0 调用路径甚至回滚,走不到子 agent
	var history []agent.ChatMsg
	for i := 0; i < 4; i++ {
		history = append(history,
			agent.ChatMsg{Role: "user", Content: "需求" + string(rune('A'+i)) + ":" + strings.Repeat("需求细节。", 800)},
			agent.ChatMsg{Role: "assistant", Content: "回复" + string(rune('A'+i)) + ":" + strings.Repeat("回复细节。", 300)})
	}
	res, err := app.CompressContext(ContextCompressRequest{
		ConvId: "ct-manual", History: history, Model: "main-model", Quality: compactQualityMax,
	})
	if err != nil {
		t.Fatalf("CompressContext: %v", err)
	}
	if !strings.Contains(res.Summary, "## 目标") || !strings.Contains(res.Summary, "手动压缩测试") {
		t.Errorf("摘要 = %q", res.Summary)
	}
	if res.CoveredCount <= 0 || res.Removed <= 0 {
		t.Errorf("covered=%d removed=%d, 都应大于 0", res.CoveredCount, res.Removed)
	}
	if res.Model == "" {
		t.Error("应返回实际使用的压缩模型")
	}
	if fake.rounds < 2 {
		t.Errorf("模型调用次数 = %d, 应至少 ls + read", fake.rounds)
	}
}

// TestCompressContextNothingToDo 历史太短时明确报错,而不是返回空摘要。
func TestCompressContextNothingToDo(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if err := app.SaveConfig(Settings{
		APIServer: "http://127.0.0.1:1", Models: []string{"m"}, DefaultModel: "m",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	_, err := app.CompressContext(ContextCompressRequest{
		ConvId: "ct-short",
		History: []agent.ChatMsg{
			{Role: "user", Content: "只有一句"}, {Role: "assistant", Content: "回复"},
		},
	})
	if err == nil {
		t.Fatal("历史不足时应返回错误")
	}
}
