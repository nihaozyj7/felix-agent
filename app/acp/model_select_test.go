package acp

import (
	"encoding/json"
	"testing"
)

// newSession 建一个会话(测试里几乎每个用例都要先建)。
func (h *harness) newSession() {
	h.t.Helper()
	if resp, _ := h.call(1, "session/new", map[string]any{"cwd": `C:\work`}); resp["error"] != nil {
		h.t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
}

// session/new 要把可选模型与当前选中项带给客户端(客户端据此画模型下拉)。
func TestSessionNewReportsModels(t *testing.T) {
	h := newHarness(t, &fakeAgent{models: []string{"fast", "smart"}, current: "fast"})
	resp, _ := h.call(1, "session/new", map[string]any{"cwd": `C:\work`})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var res NewSessionResult
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析 session/new 结果失败: %v", err)
	}
	if res.SessionID != "sess-1" {
		t.Fatalf("sessionId = %q, 期望 sess-1", res.SessionID)
	}
	if res.Models == nil {
		t.Fatal("models 字段缺失:客户端会以为本 agent 不支持选模型")
	}
	if len(res.Models.AvailableModels) != 2 {
		t.Fatalf("可选模型 %d 个, 期望 2 个: %+v", len(res.Models.AvailableModels), res.Models.AvailableModels)
	}
	if res.Models.AvailableModels[1].ModelID != "smart" || res.Models.AvailableModels[1].Name != "smart" {
		t.Fatalf("第二个模型 = %+v, 期望 modelId/name 都是 smart", res.Models.AvailableModels[1])
	}
	if res.Models.CurrentModelID != "fast" {
		t.Fatalf("currentModelId = %q, 期望 fast", res.Models.CurrentModelID)
	}
}

// agent 不提供模型选择时,models 字段整个省略:客户端据此不画下拉。
func TestSessionNewOmitsModelsWhenNone(t *testing.T) {
	h := newHarness(t, &fakeAgent{})
	resp, _ := h.call(1, "session/new", map[string]any{"cwd": `C:\work`})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(resp["result"], &raw); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	if _, ok := raw["models"]; ok {
		t.Fatalf("models 不该出现: %s", raw["models"])
	}
}

// session/set_model 切换成功,响应里回新的集合。
func TestSetModelSwitches(t *testing.T) {
	ag := &fakeAgent{models: []string{"fast", "smart"}, current: "fast"}
	h := newHarness(t, ag)
	h.newSession()
	if len(ag.newCalls) != 1 {
		t.Fatalf("session/new 未生效")
	}
	resp, _ := h.call(2, "session/set_model", map[string]any{"sessionId": "sess-1", "modelId": "smart"})
	if resp["error"] != nil {
		t.Fatalf("session/set_model 返回错误: %s", resp["error"])
	}
	var res SetModelResult
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	if res.Models.CurrentModelID != "smart" {
		t.Fatalf("currentModelId = %q, 期望 smart", res.Models.CurrentModelID)
	}
	if len(ag.setCalls) != 1 || ag.setCalls[0].ModelID != "smart" || ag.setCalls[0].SessionID != "sess-1" {
		t.Fatalf("agent 收到的切换调用不对: %+v", ag.setCalls)
	}
}

// 不在候选集里的模型名要报错,不能静默换成别的。
func TestSetModelRejectsUnknown(t *testing.T) {
	ag := &fakeAgent{models: []string{"fast"}, current: "fast"}
	h := newHarness(t, ag)
	h.newSession()
	resp, _ := h.call(2, "session/set_model", map[string]any{"sessionId": "sess-1", "modelId": "nope"})
	if resp["error"] == nil {
		t.Fatal("未知模型应当返回错误")
	}
	if len(ag.setCalls) != 0 {
		t.Fatalf("不该记录切换: %+v", ag.setCalls)
	}
}

// 缺参数时报 invalid params,而不是把空 modelId 当成「恢复默认」。
func TestSetModelRequiresModelID(t *testing.T) {
	h := newHarness(t, &fakeAgent{models: []string{"fast"}})
	h.newSession()
	resp, _ := h.call(2, "session/set_model", map[string]any{"sessionId": "sess-1"})
	if resp["error"] == nil {
		t.Fatal("缺 modelId 应当返回错误")
	}
}
