package agent

import (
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

func (*verificationHost) HTTPClient() *http.Client                             { return http.DefaultClient }
func (*verificationHost) SystemContext(string) string                          { return "" }
func (*verificationHost) ToolSchemas(map[string]bool, string) []map[string]any { return nil }
func (*verificationHost) CurrentModel(string) string                           { return "" }
func (*verificationHost) ContextOverrides(string) (int, int, float64)          { return 0, 0, 0 }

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
		NewEngine(h).Run(StreamRequest{LoopMode: enabled, Prompt: "question", RequestId: "r", ConvId: "c"}, Config{LoopModel: "reviewer", CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "model")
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
	v := verification{criteria: []string{"a", "b"}, best: -1}
	ok := checkResult{1, "PASS", "answer", "verified"}
	sources := map[string]string{"answer": "text"}
	for _, items := range [][]checkResult{{ok}, {ok, ok}, {ok, {2, "PASS", "V3", "fake"}}, {ok, {2, "BLOCKED", "", "missing"}}, {ok, {2, "unknown", "", "bad"}}} {
		if _, _, err := v.decide(items, sources); err == nil {
			t.Errorf("accepted %v", items)
		}
	}
	artifact := verification{criteria: []string{"实证：生成文件"}}
	if feedback, _, err := artifact.decide([]checkResult{ok}, sources); feedback == "" || err != nil {
		t.Fatal("不能仅凭模型声明判定实证通过")
	}
	v.best = -1
	for n := 0; n < 4; n++ {
		feedback, _, err := v.decide([]checkResult{ok, {2, "UNVERIFIED", "", "test"}}, sources)
		if (n < 3 && (err != nil || feedback == "")) || (n == 3 && err == nil) {
			t.Fatalf("停滞检测 %d: %v", n, err)
		}
	}
}
func TestVerificationRegressionAndExpiry(t *testing.T) {
	v := verification{criteria: []string{"实证：a", "实证：b"}, best: -1}
	v.record("read", "{}", "old", nil)
	v.invalidate()
	v.record("edit", "{}", "new", nil)
	if v.expired != 1 || len(v.evidence) != 1 || v.evidenceSeq != 2 {
		t.Fatal("旧记录未失效")
	}
	sources := map[string]string{"E2": "new", "answer": "ok"}
	items := []checkResult{{1, "PASS", "E1", "a"}, {2, "FAIL", "", "b"}}
	if _, _, err := v.decide(items, sources); err == nil {
		t.Fatal("接受了过期证据")
	}
	items[0].Source = "E2"
	if _, _, err := v.decide(items, sources); err != nil {
		t.Fatal(err)
	}
	items[0].Source = "answer"
	items[1] = checkResult{2, "PASS", "E2", "b"}
	feedback, _, err := v.decide(items, sources)
	if err != nil || !strings.Contains(feedback, "【回归】R1") || items[0].Status != "UNVERIFIED" || len(v.regressed) != 1 {
		t.Fatalf("回归未反馈: %s %v", feedback, err)
	}
}
