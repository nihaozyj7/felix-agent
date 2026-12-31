package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type verificationHost struct{ emitOnlyHost }

func (*verificationHost) HTTPClient() *http.Client                                   { return http.DefaultClient }
func (*verificationHost) SystemContext(string) string                                { return "" }
func (*verificationHost) ToolSchemas(map[string]bool, string, bool) []map[string]any { return nil }
func (*verificationHost) CurrentModel(string) string                                 { return "" }
func (*verificationHost) ContextOverrides(string) (int, int, float64)                { return 0, 0, 0 }

func TestLoopVerification(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		replies := []string{"correct"}
		if enabled {
			replies = []string{`["答复：answer"]`, "old", `[{"id":1,"status":"FAIL","detail":"pleasefix"}]`, "correct", `[{"id":1,"status":"PASS","detail":"correct","source":"answer"}]`}
		}
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := int(calls.Add(1)) - 1
			body, _ := io.ReadAll(r.Body)
			var payload struct{ Model string }
			want := "model"
			if enabled && n%2 == 0 {
				want = "reviewer"
			}
			if json.Unmarshal(body, &payload) != nil || payload.Model != want {
				t.Errorf("call %d model=%s want %s", n, payload.Model, want)
			}
			if n == 3 && !strings.Contains(string(body), "pleasefix") {
				t.Error("缺少修复反馈")
			}
			if n == 4 && strings.Contains(string(body), "pleasefix") {
				t.Error("验收上下文不独立")
			}
			if n >= len(replies) {
				t.Error("额外模型调用")
				http.Error(w, "unexpected", 400)
				return
			}
			b, _ := json.Marshal(replies[n])
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", b)
		}))
		h := &verificationHost{}
		NewEngine(h).Run(StreamRequest{LoopMode: enabled, Prompt: "question", RequestId: "r", ConvId: "c"}, Config{LoopLevel: "standard", LoopModel: "reviewer", CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "model")
		server.Close()
		var stages []string
		for _, ev := range h.events {
			if ev.LoopReport == "" {
				continue
			}
			var report struct {
				Criteria []string
				Checks   []checkResult
			}
			if ev.Kind != "tool_result" || json.Unmarshal([]byte(ev.LoopReport), &report) != nil || len(report.Criteria) != 1 {
				t.Fatalf("无效面板事件: %+v", ev)
			}
			if len(report.Checks) == 0 {
				stages = append(stages, "plan")
			} else {
				stages = append(stages, report.Checks[0].Status)
			}
		}
		if (enabled && strings.Join(stages, ",") != "plan,FAIL,PASS") || (!enabled && len(stages) != 0) {
			t.Fatalf("面板阶段错误: %v", stages)
		}
		last := h.events[len(h.events)-1]
		if last.Kind != "done" || last.Content != "correct" || int(calls.Load()) != len(replies) {
			t.Fatalf("%d: %+v", calls.Load(), last)
		}
	}
}

func TestVerificationFailureNotEvidence(t *testing.T) {
	v := verification{}
	v.record("write", "{}", "", fmt.Errorf("failed"))
	if len(v.evidence) != 0 || len(v.failures) != 1 {
		t.Fatal("失败工具不能作为通过证据")
	}
}

func TestVerificationRejectsInvalid(t *testing.T) {
	v := verification{criteria: []string{"a", "b"}}
	ok := checkResult{1, "PASS", "answer", "verified"}
	sources := map[string]string{"answer": "text"}
	// 输出不合规（漏项、重复编号、未知状态、需用户介入）仍返回错误。
	for _, items := range [][]checkResult{{ok}, {ok, ok}, {ok, {2, "unknown", "", "bad"}}, {ok, {2, "BLOCKED", "", "missing"}}} {
		if _, _, err := v.decide(items, sources); err == nil {
			t.Errorf("accepted %v", items)
		}
	}
	artifact := verification{criteria: []string{"实证：生成文件"}}
	if feedback, _, err := artifact.decide([]checkResult{ok}, sources); feedback == "" || err != nil {
		t.Fatal("不能仅凭模型声明判定实证通过")
	}
	// 引用无效来源是验收模型的引用错误：改判 UNVERIFIED 交回主 Agent，不终止请求。
	invalid := []checkResult{ok, {2, "PASS", "V3", "fake"}}
	feedback, _, err := v.decide(invalid, sources)
	if err != nil || feedback == "" || invalid[1].Status != "UNVERIFIED" {
		t.Fatalf("无效来源应改判并交回修复: %s %v", feedback, err)
	}
	feedback, _, err = v.decide([]checkResult{ok, {2, "UNVERIFIED", "", "test"}}, sources)
	if err != nil || feedback == "" {
		t.Fatalf("失败项应返回修复反馈: %v", err)
	}
}
func TestVerificationRegressionAndExpiry(t *testing.T) {
	v := verification{criteria: []string{"实证：a", "实证：b"}}
	v.record("read", "{}", "old", nil)
	v.invalidate()
	v.record("edit", "{}", "new", nil)
	if v.expired != 1 || len(v.evidence) != 1 || v.evidenceSeq != 2 {
		t.Fatal("旧记录未失效")
	}
	sources := map[string]string{"E2": "new", "answer": "ok"}
	stale := []checkResult{{1, "PASS", "E1", "a"}, {2, "FAIL", "", "b"}}
	if feedback, _, err := v.decide(stale, sources); err != nil || feedback == "" || stale[0].Status != "UNVERIFIED" {
		t.Fatalf("过期证据不能算通过: %s %v", feedback, err)
	}
	if _, _, err := v.decide([]checkResult{{1, "PASS", "E2", "a"}, {2, "FAIL", "", "b"}}, sources); err != nil {
		t.Fatal(err)
	}
	last := []checkResult{{1, "PASS", "answer", "a"}, {2, "PASS", "E2", "b"}}
	feedback, _, err := v.decide(last, sources)
	if err != nil || !strings.Contains(feedback, "【回归】R1") || last[0].Status != "UNVERIFIED" || len(v.regressed) != 1 {
		t.Fatalf("回归未反馈: %s %v", feedback, err)
	}
}

type visualHost struct{ verificationHost }

func (*visualHost) ToolSchemas(map[string]bool, string, bool) []map[string]any {
	return []map[string]any{{"type": "function", "function": map[string]any{"name": "view_image"}}}
}
func (*verificationHost) ToolLabel(name string) string                              { return name }
func (*verificationHost) ToolAskConfirmed(string) bool                              { return false }
func (*verificationHost) OutsideWriteTarget(string, json.RawMessage, string) string { return "" }
func (*verificationHost) FeedResult(_ context.Context, _ string, _ string, _ json.RawMessage, result string, _ error) (string, string) {
	return result, ""
}

func (*visualHost) FindTool(name string) (*Tool, bool) { return readTool(name), true }
func (*visualHost) ExecuteTool(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	if !AttachImage(ctx, VisionImage{Name: "result.png", DataURI: "data:image/png;base64,QUJD"}) {
		return "", fmt.Errorf("未收集图片")
	}
	return "result.png", nil
}
func TestLoopVisualResume(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"tc","type":"function","function":{"name":"view_image","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		if !strings.Contains(string(body), "base64,QUJD") || !strings.Contains(string(body), "I1") {
			t.Error("未传递图片证据")
		}
		b, _ := json.Marshal(`[{"id":1,"status":"PASS","source":"I1","detail":"ok"}]`)
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", b)
	}))
	defer server.Close()
	h := &visualHost{}
	v := verification{cfg: Config{CompressThreshold: 70, VisionModels: []string{"reviewer"}}, roundLimit: 5, visual: true, host: h, base: server.URL, model: "reviewer", system: "system"}
	note, err := v.resume(`{"request":"original","guidance":["update"],"criteria":["视觉：效果"],"round":2,"seq":5,"checks":[{"id":1,"status":"PASS"}]}`)
	if err != nil || !strings.Contains(note, "update") || !v.previous[1] || v.evidenceSeq != 5 || len(v.evidence) != 0 {
		t.Fatal(note, err)
	}
	feedback, err := v.check(context.Background(), "answer", &Usage{})
	if err != nil || feedback != "" || calls.Load() != 2 || v.reviews != 3 {
		t.Fatal(feedback, err)
	}
	report := h.events[len(h.events)-1].LoopReport
	if strings.Contains(report, "base64") || !strings.Contains(report, "original") {
		t.Fatal(report)
	}
	feedback, _, err = v.decide([]checkResult{{ID: 1, Status: "PASS", Detail: "ok", Source: "E1"}}, map[string]string{"E1": "text"})
	if err != nil || !strings.Contains(feedback, "UNVERIFIED") {
		t.Fatal(feedback, err)
	}
}

func TestLoopProgressLimitsAndRelease(t *testing.T) {
	v := verification{criteria: []string{"实证：测试", "实证：交付：推送"}}
	rows := []checkResult{{1, "FAIL", "F1", "测试失败"}, {2, "UNVERIFIED", "", "等待"}}
	feedback, _, err := v.decide(rows, nil)
	if err != nil || feedback == "" || v.delivering {
		t.Fatal(feedback, err)
	}
	rows[0] = checkResult{1, "PASS", "E1", "测试通过"}
	sources := map[string]string{"E1": "ok"}
	feedback, _, err = v.decide(rows, sources)
	if err != nil || !v.delivering || feedback == "" {
		t.Fatal(feedback, err)
	}
	if v.maxRounds() != 1 {
		t.Fatalf("默认档位应为 1 轮, got %d", v.maxRounds())
	}
	v.roundLimit = 5
	if v.maxRounds() != 5 {
		t.Fatalf("严格档位应为 5 轮, got %d", v.maxRounds())
	}
}

// 档位轮次用尽后必须放行主 Agent 把候选答复交付给用户，不能再把请求打成「已达验收上限」错误终态。
func TestLoopReleasesAfterRoundLimit(t *testing.T) {
	replies := []string{`["实证：测试"]`, "first", `[{"id":1,"status":"FAIL","detail":"pleasefix"}]`, "correct"}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1)) - 1
		body, _ := io.ReadAll(r.Body)
		var payload struct{ Model string }
		want := "model"
		if n%2 == 0 {
			want = "reviewer"
		}
		if json.Unmarshal(body, &payload) != nil || payload.Model != want {
			t.Errorf("call %d model=%s want %s", n, payload.Model, want)
		}
		if n >= len(replies) {
			t.Error("额外模型调用")
			http.Error(w, "unexpected", 400)
			return
		}
		b, _ := json.Marshal(replies[n])
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", b)
	}))
	h := &verificationHost{}
	NewEngine(h).Run(StreamRequest{LoopMode: true, Prompt: "question", RequestId: "r", ConvId: "c"},
		Config{LoopLevel: "fast", LoopModel: "reviewer", CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "model")
	server.Close()
	last := h.events[len(h.events)-1]
	if last.Kind != "done" || last.Content != "correct" || int(calls.Load()) != len(replies) {
		t.Fatalf("轮次用尽后应放行主 Agent 交付: calls=%d %+v", calls.Load(), last)
	}
}

// 验收模型输出不合规只作废本轮：plan 阶段放行收尾，review 阶段交回反馈，都不终止请求。
func TestInvalidReviewOutputKeepsRequest(t *testing.T) {
	for _, plan := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			b, _ := json.Marshal("not json")
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", b)
		}))
		h := &verificationHost{}
		v := verification{cfg: Config{CompressThreshold: 70}, roundLimit: 1, host: h, base: server.URL, model: "reviewer", system: "system"}
		if !plan {
			v.criteria = []string{"实证：测试"}
		}
		feedback, err := v.check(context.Background(), "answer", &Usage{})
		server.Close()
		if err != nil {
			t.Fatalf("plan=%v 验收输出无效不应终止请求: %v", plan, err)
		}
		if plan && (feedback != "" || !v.released) {
			t.Fatalf("plan=%v 应放行主 Agent 收尾: %q released=%v", plan, feedback, v.released)
		}
		if !plan && (feedback == "" || v.validReview || v.reviews != 1) {
			t.Fatalf("plan=%v 应作废本轮并交回反馈: %q", plan, feedback)
		}
	}
}
