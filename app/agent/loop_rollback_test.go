package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
)

// 流式尝试失败回滚(B03):
//  - 失败前已经推给前端的思考/正文/工具占位必须由 rollback 事件整体撤回;
//  - 只撤回当前失败尝试的段,之前已完成的工具轮次不受影响;
//  - 重试成功、重试耗尽(最终失败)、上下文超限重试三条路径都要覆盖。

type rollbackHost struct {
	verificationHost
	// handle 按第几次模型调用(从 1 起)返回状态码与响应体
	handle    func(call int) (status int, body string)
	calls     int
	compacted int
}

func (h *rollbackHost) HTTPClient() *http.Client { return &http.Client{Transport: h} }

func (h *rollbackHost) RoundTrip(req *http.Request) (*http.Response, error) {
	_ = req.Body.Close()
	h.calls++
	status, body := h.handle(h.calls)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

// Compact 模拟强制压缩:只要还有消息就删掉最旧一条,返回 removed > 0 走重试分支。
func (h *rollbackHost) Compact(_ context.Context, _ string, _ string, _ string, messages *[]map[string]any, _ int) (int, int, string) {
	h.compacted++
	if len(*messages) == 0 {
		return 0, 0, ""
	}
	*messages = (*messages)[1:]
	return 1, 0, ""
}

// partialChat 模拟断流前已经推送了部分内容的响应(无 finish_reason、无 [DONE])。
func partialChat(thinking, text, toolName string) string {
	var b strings.Builder
	if thinking != "" {
		fmt.Fprintf(&b, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":%q}}]}\n\n", thinking)
	}
	if text != "" {
		fmt.Fprintf(&b, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", text)
	}
	if toolName != "" {
		fmt.Fprintf(&b, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"tc\",\"function\":{\"name\":%q,\"arguments\":\"{\"}}]}}]}\n\n", toolName)
	}
	return b.String()
}

func okChat(content string) string {
	return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", content)
}

func rollbackEvents(events []StreamEvent) []StreamEvent {
	var out []StreamEvent
	for _, ev := range events {
		if ev.Kind == "rollback" {
			out = append(out, ev)
		}
	}
	return out
}

func runRollbackCase(t *testing.T, handle func(call int) (int, string)) (*rollbackHost, []StreamEvent) {
	t.Helper()
	h := &rollbackHost{handle: handle}
	cfg := Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}
	NewEngine(h).Run(StreamRequest{
		Prompt: "hi", ConvId: "c", RequestId: "r",
		// 带一段旧历史,超限用例里压缩掉最旧一条后估算确实变小(真实宿主行为)
		History: []ChatMsg{
			{Role: "user", Content: strings.Repeat("旧消息", 100)},
			{Role: "assistant", Content: strings.Repeat("旧答复", 100)},
		},
	}, cfg, t.TempDir(), "http://mock", "key", "m")
	return h, h.events
}

// 第一次尝试吐出半截思考/正文/工具名后断流 → 回滚这些段,重试成功的段保留。
func TestRetryRollsBackFailedAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, events := runRollbackCase(t, func(call int) (int, string) {
			if call == 1 {
				return 200, partialChat("半截思考", "问题出在数据库连接……", "write")
			}
			return 200, okChat("问题出在缓存模块。")
		})
		rolls := rollbackEvents(events)
		if len(rolls) != 1 {
			t.Fatalf("应恰好回滚一次失败尝试, got %d", len(rolls))
		}
		got := rolls[0].SegIds
		want := []string{"think-0-1", "text-0", "stream-0-0"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("回滚的段 id = %v, want %v(只含本次失败尝试)", got, want)
		}
		// rollback 必须在 model_retry 之前到达:先撤掉半截内容,再提示正在重试
		rollAt, retryAt := -1, -1
		for i, ev := range events {
			if ev.Kind == "rollback" && rollAt < 0 {
				rollAt = i
			}
			if ev.Kind == "model_retry" && retryAt < 0 {
				retryAt = i
			}
		}
		if rollAt < 0 || retryAt < 0 || rollAt > retryAt {
			t.Fatalf("事件顺序错误: rollback@%d model_retry@%d", rollAt, retryAt)
		}
		last := events[len(events)-1]
		if last.Kind != "done" || last.Content != "问题出在缓存模块。" {
			t.Fatalf("终态应只用成功尝试的内容, got %s %q", last.Kind, last.Content)
		}
		// 成功尝试的段不能被回滚名单波及(text-0-r1 不在回滚里)
		for _, id := range got {
			if strings.Contains(id, "-r1") {
				t.Fatalf("回滚名单不应包含成功尝试的段: %v", got)
			}
		}
	})
}

// 重试全部耗尽:每一次失败尝试的段都被回滚,最终 error 前不留半截内容。
func TestExhaustedRetryRollsBackFinalAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, events := runRollbackCase(t, func(call int) (int, string) {
			return 200, partialChat("", fmt.Sprintf("第%d次半截正文", call), "")
		})
		rolls := rollbackEvents(events)
		want := [][]string{
			{"text-0"},
			{"text-0-r1"},
			{"text-0-r2"},
			{"text-0-r3"},
		}
		if len(rolls) != len(want) {
			t.Fatalf("4 次尝试应各回滚一次, got %d: %+v", len(rolls), rolls)
		}
		for i, r := range rolls {
			if strings.Join(r.SegIds, ",") != strings.Join(want[i], ",") {
				t.Fatalf("第 %d 次回滚 = %v, want %v", i+1, r.SegIds, want[i])
			}
		}
		last := events[len(events)-1]
		if last.Kind != "error" || !strings.Contains(last.Error, "模型调用失败") {
			t.Fatalf("最终应为 error 终态, got %s %q", last.Kind, last.Error)
		}
		for _, ev := range events {
			if ev.Kind == "done" {
				t.Fatalf("重试耗尽不应发 done: %+v", ev)
			}
		}
	})
}

// 上下文超限:不重试同一轮,改为压缩后下一轮重试;成功返回后终态内容干净。
func TestOverflowRetryRecoversAfterCompact(t *testing.T) {
	h, events := runRollbackCase(t, func(call int) (int, string) {
		if call == 1 {
			return 400, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`
		}
		return 200, okChat("压缩后成功")
	})
	if h.compacted != 1 {
		t.Fatalf("超限应触发一次强制压缩, got %d", h.compacted)
	}
	last := events[len(events)-1]
	if last.Kind != "done" || last.Content != "压缩后成功" {
		t.Fatalf("超限重试后应正常完成, got %s %q %s (calls=%d compacted=%d)", last.Kind, last.Content, last.Error, h.calls, h.compacted)
	}
	// 第 1 次尝试在收到 400 前没有推送任何段,不应有回滚事件
	if rolls := rollbackEvents(events); len(rolls) != 0 {
		t.Fatalf("无段可回滚时不应发 rollback: %+v", rolls)
	}
}

// 失败尝试的段回滚后,后续历史构建只看成功段:segments 里不再有失败正文。
func TestRetryRollbackLeavesOnlySuccessfulSegments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, events := runRollbackCase(t, func(call int) (int, string) {
			if call == 1 {
				return 200, partialChat("", "错误尝试正文", "")
			}
			return 200, okChat("正确正文")
		})
		// 按事件顺序模拟前端段模型:begin/delta 建段,rollback 删段
		segments := map[string]string{}
		for _, ev := range events {
			switch ev.Kind {
			case "text_begin":
				segments[ev.SegId] = ""
			case "text_delta":
				segments[ev.SegId] += ev.Delta
			case "rollback":
				for _, id := range ev.SegIds {
					delete(segments, id)
				}
			}
		}
		var texts []string
		for _, s := range segments {
			texts = append(texts, s)
		}
		if len(segments) != 1 || texts[0] != "正确正文" {
			t.Fatalf("回滚后应只剩成功段: %v", segments)
		}
	})
}
