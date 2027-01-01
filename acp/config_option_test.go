package acp

import (
	"encoding/json"
	"testing"
)

// parseConfigOptions 把响应里的 configOptions 解出来。
func parseConfigOptions(t *testing.T, raw json.RawMessage) []SessionConfigOption {
	t.Helper()
	var opts []SessionConfigOption
	if err := json.Unmarshal(raw, &opts); err != nil {
		t.Fatalf("解析 configOptions 失败: %v (%s)", err, raw)
	}
	return opts
}

// modelOption 取唯一的模型配置项,断言其基本形状。
func modelOption(t *testing.T, opts []SessionConfigOption) SessionConfigOption {
	t.Helper()
	if len(opts) != 1 {
		t.Fatalf("configOptions 应有 1 项(模型), got %d: %+v", len(opts), opts)
	}
	o := opts[0]
	if o.ID != "model" || o.Category != "model" || o.Type != "select" {
		t.Fatalf("模型配置项形状不对: %+v", o)
	}
	if o.Name == "" {
		t.Fatalf("模型配置项缺 name: %+v", o)
	}
	return o
}

// session/new 同时带旧 models 字段与 ACP v1 configOptions(同源),两者 currentValue 一致。
func TestSessionNewIncludesConfigOptions(t *testing.T) {
	h := newHarness(t, &fakeAgent{models: []string{"fast", "smart"}, current: "fast"})
	resp, _ := h.call(1, "session/new", map[string]any{"cwd": `C:\work`})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var res struct {
		SessionID     string                `json:"sessionId"`
		Models        *SessionModels        `json:"models"`
		ConfigOptions []SessionConfigOption `json:"configOptions"`
	}
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	if res.SessionID != "sess-1" {
		t.Fatalf("sessionId = %q, 期望 sess-1", res.SessionID)
	}
	// 旧接口保持原样
	if res.Models == nil || res.Models.CurrentModelID != "fast" || len(res.Models.AvailableModels) != 2 {
		t.Fatalf("旧 models 字段被破坏: %+v", res.Models)
	}
	o := modelOption(t, res.ConfigOptions)
	if o.CurrentValue != "fast" {
		t.Fatalf("currentValue = %q, 期望 fast", o.CurrentValue)
	}
	if len(o.Options) != 2 {
		t.Fatalf("候选模型 %d 个, 期望 2 个: %+v", len(o.Options), o.Options)
	}
	if o.Options[0].Value != "fast" || o.Options[0].Name != "fast" {
		t.Fatalf("第一个候选项 = %+v", o.Options[0])
	}
	if o.Options[1].Value != "smart" || o.Options[1].Name != "smart" {
		t.Fatalf("第二个候选项 = %+v", o.Options[1])
	}
}

// 不提供模型选择时 configOptions 与 models 都整个省略。
func TestSessionNewOmitsConfigOptionsWhenNone(t *testing.T) {
	h := newHarness(t, &fakeAgent{})
	resp, _ := h.call(1, "session/new", map[string]any{"cwd": `C:\work`})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(resp["result"], &raw); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	if _, ok := raw["configOptions"]; ok {
		t.Fatalf("configOptions 不该出现: %s", raw["configOptions"])
	}
	if _, ok := raw["models"]; ok {
		t.Fatalf("models 不该出现: %s", raw["models"])
	}
}

// session/set_config_option 切模型走 Agent.SetModel,响应回完整 configOptions。
func TestSetConfigOptionSwitchesModel(t *testing.T) {
	ag := &fakeAgent{models: []string{"fast", "smart"}, current: "fast"}
	h := newHarness(t, ag)
	h.newSession()
	resp, _ := h.call(2, "session/set_config_option", map[string]any{
		"sessionId": "sess-1", "configId": "model", "value": "smart",
	})
	if resp["error"] != nil {
		t.Fatalf("session/set_config_option 返回错误: %s", resp["error"])
	}
	var res SetConfigOptionResult
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	o := modelOption(t, res.ConfigOptions)
	if o.CurrentValue != "smart" {
		t.Fatalf("currentValue = %q, 期望 smart", o.CurrentValue)
	}
	if len(ag.setCalls) != 1 || ag.setCalls[0].SessionID != "sess-1" || ag.setCalls[0].ModelID != "smart" {
		t.Fatalf("agent 收到的切换调用不对: %+v", ag.setCalls)
	}

	// 旧接口 session/set_model 仍可用,且与 configOptions 共享同一份会话模型状态
	resp, _ = h.call(3, "session/set_model", map[string]any{"sessionId": "sess-1", "modelId": "fast"})
	if resp["error"] != nil {
		t.Fatalf("session/set_model 返回错误: %s", resp["error"])
	}
	var legacy SetModelResult
	if err := json.Unmarshal(resp["result"], &legacy); err != nil {
		t.Fatalf("解析旧接口结果失败: %v", err)
	}
	if legacy.Models.CurrentModelID != "fast" {
		t.Fatalf("旧接口 currentModelId = %q, 期望 fast", legacy.Models.CurrentModelID)
	}
	resp, _ = h.call(4, "session/set_config_option", map[string]any{
		"sessionId": "sess-1", "configId": "model", "value": "smart",
	})
	if resp["error"] != nil {
		t.Fatalf("session/set_config_option 返回错误: %s", resp["error"])
	}
	_ = json.Unmarshal(resp["result"], &res)
	if o := modelOption(t, res.ConfigOptions); o.CurrentValue != "smart" {
		t.Fatalf("旧接口切回后 configOptions.currentValue = %q, 期望 smart", o.CurrentValue)
	}
}

// session/set_config_option 的坏参数一律报 invalid params,且不触碰 agent。
func TestSetConfigOptionRejectsBadRequests(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
	}{
		{"未知配置项", map[string]any{"sessionId": "sess-1", "configId": "mode", "value": "code"}},
		{"缺 sessionId", map[string]any{"configId": "model", "value": "smart"}},
		{"缺 configId", map[string]any{"sessionId": "sess-1", "value": "smart"}},
		{"缺 value", map[string]any{"sessionId": "sess-1", "configId": "model"}},
		{"value 为布尔", map[string]any{"sessionId": "sess-1", "configId": "model", "value": true}},
		{"type 不符", map[string]any{"sessionId": "sess-1", "configId": "model", "type": "boolean", "value": "smart"}},
		{"模型不在列表", map[string]any{"sessionId": "sess-1", "configId": "model", "value": "nope"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ag := &fakeAgent{models: []string{"fast", "smart"}, current: "fast"}
			h := newHarness(t, ag)
			h.newSession()
			resp, _ := h.call(2, "session/set_config_option", c.params)
			if resp["error"] == nil {
				t.Fatalf("应当返回错误, got %s", resp["result"])
			}
			var rpcErr RPCError
			if err := json.Unmarshal(resp["error"], &rpcErr); err != nil {
				t.Fatalf("解析错误失败: %v", err)
			}
			if rpcErr.Code != CodeInvalidParams {
				t.Fatalf("错误码 = %d, 期望 %d", rpcErr.Code, CodeInvalidParams)
			}
			if len(ag.setCalls) != 0 {
				t.Fatalf("不该记录切换: %+v", ag.setCalls)
			}
		})
	}
}

// session/new 的初始 configOptions:有效值按 set_config_option 应用;未知项/不可用值忽略。
func TestSessionNewInitialConfigOptions(t *testing.T) {
	ag := &fakeAgent{models: []string{"fast", "smart"}, current: "fast"}
	h := newHarness(t, ag)
	resp, _ := h.call(1, "session/new", map[string]any{
		"cwd": `C:\work`,
		"configOptions": []map[string]any{
			{"configId": "model", "value": "smart"},
			{"configId": "mode", "value": "code"},
		},
	})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var res struct {
		Models        *SessionModels        `json:"models"`
		ConfigOptions []SessionConfigOption `json:"configOptions"`
	}
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	if o := modelOption(t, res.ConfigOptions); o.CurrentValue != "smart" {
		t.Fatalf("初始配置未生效: currentValue = %q, 期望 smart", o.CurrentValue)
	}
	if res.Models == nil || res.Models.CurrentModelID != "smart" {
		t.Fatalf("旧 models 字段未同步: %+v", res.Models)
	}
	if len(ag.setCalls) != 1 || ag.setCalls[0].ModelID != "smart" {
		t.Fatalf("agent 收到的切换调用不对: %+v", ag.setCalls)
	}
}

// 初始 configOptions 里不可用/不认识的项静默忽略,保持默认值。
func TestSessionNewInitialConfigOptionsIgnoreUnusable(t *testing.T) {
	ag := &fakeAgent{models: []string{"fast", "smart"}, current: "fast"}
	h := newHarness(t, ag)
	resp, _ := h.call(1, "session/new", map[string]any{
		"cwd": `C:\work`,
		"configOptions": []map[string]any{
			{"configId": "model", "value": "nope"}, // 模型已不在列表
			{"configId": "model2", "value": "x"},   // 未知配置项
			{"configId": "brave", "type": "boolean", "value": true},
		},
	})
	if resp["error"] != nil {
		t.Fatalf("不可用的初始配置应被忽略而不是报错: %s", resp["error"])
	}
	var res struct {
		ConfigOptions []SessionConfigOption `json:"configOptions"`
	}
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析结果失败: %v", err)
	}
	if o := modelOption(t, res.ConfigOptions); o.CurrentValue != "fast" {
		t.Fatalf("不可用值不该改变当前值: currentValue = %q", o.CurrentValue)
	}
	if len(ag.setCalls) != 0 {
		t.Fatalf("不该记录切换: %+v", ag.setCalls)
	}
}

// 初始 configOptions 形状不对(缺 configId / 重复 / 值类型不对)→ invalid params,且不建会话。
func TestSessionNewInitialConfigOptionsRejectsBadShape(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
	}{
		{"非数组", map[string]any{"cwd": `C:\work`, "configOptions": "model=smart"}},
		{"缺 configId", map[string]any{"cwd": `C:\work`, "configOptions": []map[string]any{{"value": "smart"}}}},
		{"重复 configId", map[string]any{"cwd": `C:\work`, "configOptions": []map[string]any{
			{"configId": "model", "value": "fast"}, {"configId": "model", "value": "smart"},
		}}},
		{"缺 value", map[string]any{"cwd": `C:\work`, "configOptions": []map[string]any{{"configId": "model"}}}},
		{"模型值非字符串", map[string]any{"cwd": `C:\work`, "configOptions": []map[string]any{{"configId": "model", "value": 1}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ag := &fakeAgent{models: []string{"fast", "smart"}, current: "fast"}
			h := newHarness(t, ag)
			resp, _ := h.call(1, "session/new", c.params)
			if resp["error"] == nil {
				t.Fatalf("应当返回错误, got %s", resp["result"])
			}
			var rpcErr RPCError
			if err := json.Unmarshal(resp["error"], &rpcErr); err != nil {
				t.Fatalf("解析错误失败: %v", err)
			}
			if rpcErr.Code != CodeInvalidParams {
				t.Fatalf("错误码 = %d, 期望 %d", rpcErr.Code, CodeInvalidParams)
			}
			if len(ag.newCalls) != 0 {
				t.Fatalf("参数校验失败时不该建会话: %+v", ag.newCalls)
			}
		})
	}
}

// modelConfigOptions:带描述逐项透传,Name 为空时退回 ModelID;无候选模型返回 nil。
func TestModelConfigOptionsConversion(t *testing.T) {
	opts := modelConfigOptions(SessionModels{
		AvailableModels: []ModelInfo{
			{ModelID: "m1", Name: "Model 1", Description: "最快"},
			{ModelID: "m2"},
		},
		CurrentModelID: "m1",
	})
	o := modelOption(t, opts)
	if o.CurrentValue != "m1" || len(o.Options) != 2 {
		t.Fatalf("转换结果不符: %+v", o)
	}
	if o.Options[0].Description != "最快" {
		t.Fatalf("描述未透传: %+v", o.Options[0])
	}
	if o.Options[1].Name != "m2" {
		t.Fatalf("Name 为空应退回 ModelID, got %q", o.Options[1].Name)
	}
	if got := modelConfigOptions(SessionModels{}); got != nil {
		t.Fatalf("无候选模型应返回 nil, got %+v", got)
	}
}
