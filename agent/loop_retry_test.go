package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// 用虚拟时钟跑真实 SSE 解析与退避，不让测试真的等六分钟。
type retryHost struct {
	verificationHost
	reply func(model string) io.ReadCloser
}

func (h *retryHost) HTTPClient() *http.Client { return &http.Client{Transport: h} }
func (h *retryHost) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var payload struct{ Model string }
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: h.reply(payload.Model)}, nil
}

func longBrokenStream() io.ReadCloser {
	r, w := io.Pipe()
	go func() {
		defer w.Close()
		for range 3 {
			if _, err := fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"思考"}}]}`+"\n\n"); err != nil {
				return
			}
			time.Sleep(120 * time.Second)
		}
	}()
	return r
}

func TestLoopRetryInterruptedStream(t *testing.T) {
	for _, tc := range []struct {
		name   string
		phase  int // 0 整理清单、1 主 Agent、2 复核
		broken func() io.ReadCloser
	}{
		{"清单长思考断流", 0, longBrokenStream},
		{"主任务长思考断流", 1, longBrokenStream},
		{"复核长思考断流", 2, longBrokenStream},
		{"思考后只有结束标记", 1, func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(`data: {"choices":[{"delta":{"reasoning_content":"思考"}}]}` + "\n\ndata: [DONE]\n\n"))
		}},
		{"主任务工具参数中途断开", 1, func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc","function":{"name":"write","arguments":"{"}}]}}]}` + "\n\n"))
		}},
		{"复核 JSON 中途断开", 2, func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(`data: {"choices":[{"delta":{"content":"[{"}}]}` + "\n\n"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				replies := []string{`["答复：answer"]`, "correct", `[{"id":1,"status":"PASS","detail":"ok","source":"answer"}]`}
				h := &retryHost{}
				calls, phase := 0, 0
				h.reply = func(model string) io.ReadCloser {
					calls++
					if phase >= len(replies) || (phase == 1) != (model == "writer") {
						t.Fatalf("意外调用 %d: %s", calls, model)
					}
					if calls == tc.phase+1 {
						return tc.broken()
					}
					content := replies[phase]
					phase++
					return io.NopCloser(strings.NewReader(fmt.Sprintf(`data: {"choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\n", content)))
				}
				cfg := Config{LoopModel: "judge", CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}
				NewEngine(h).Run(StreamRequest{LoopMode: true, Prompt: "test", ConvId: "c", RequestId: "r"}, cfg, t.TempDir(), "http://mock", "key", "writer")
				retries, passed := 0, false
				for _, ev := range h.events {
					if ev.Kind == "model_retry" {
						retries++
						if strings.HasPrefix(ev.Content, "验收 · ") != (tc.phase != 1) {
							t.Errorf("重试阶段错误: %s", ev.Content)
						}
					}
					if strings.Contains(ev.LoopReport, "PASS") {
						passed = true
					}
				}
				last := h.events[len(h.events)-1]
				if calls != 4 || retries != 1 || !passed || last.Kind != "done" || last.Content != "correct" {
					t.Fatalf("请求=%d 重试=%d 通过=%v 终态=%s %s", calls, retries, passed, last.Kind, last.Error)
				}
			})
		})
	}
}

// 快速档仅有一次复核。即使连接一直失败，恢复也不能跳过这次未完成的验收。
func TestReviewRetryExhaustionAndCancel(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", stop), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				calls := 0
				h := &retryHost{reply: func(string) io.ReadCloser {
					calls++
					return longBrokenStream()
				}}
				v := verification{
					cfg: Config{CompressThreshold: 70}, host: h, system: "system", model: "judge", base: "http://mock",
					criteria: []string{"答复：answer"}, req: StreamRequest{LoopTask: "task"},
				}
				var saved []byte
				v.persist = func(b []byte) error { saved = b; return nil }
				start := time.Now()
				if stop {
					time.AfterFunc(360*time.Second+time.Millisecond, cancel) // 第一次退避中停止
				}
				_, err := v.check(ctx, "candidate", &Usage{})
				if err == nil || len(saved) == 0 {
					t.Fatalf("err=%v, checkpoint=%s", err, saved)
				}
				if stop {
					if err != context.Canceled || calls != 1 {
						t.Fatalf("取消后不应重发: %d %v", calls, err)
					}
				} else if calls != 4 || time.Since(start) != (4*360+7)*time.Second || !strings.Contains(err.Error(), "已重试 3 次") {
					t.Fatalf("重试次数或退避错误: %d %s %v", calls, time.Since(start), err)
				}
				var resumed verification
				if _, err := resumed.resume(string(saved)); err != nil || resumed.reviews != 0 || resumed.released || len(resumed.criteria) != 1 {
					t.Fatalf("检查点丢失未完成的复核: %s %v", saved, err)
				}
			})
		})
	}
}
