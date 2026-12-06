package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// inspectTestHistory 造 n 个用户回合(每回合 user + assistant)。
func inspectTestHistory(n int) []agent.ChatMsg {
	var h []agent.ChatMsg
	for i := 0; i < n; i++ {
		h = append(h,
			agent.ChatMsg{Role: "user", Content: "需求" + string(rune('A'+i))},
			agent.ChatMsg{Role: "assistant", Content: "回复" + string(rune('A'+i))})
	}
	return h
}

// TestInspectContext 概览口径:总量 = 固定开销 + 消息,触发线由阈值算出,
// 清单里能看到 system / 工具 schema / 摘要块与逐条消息。
func TestInspectContext(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if err := app.SaveConfig(Settings{
		APIServer: "http://127.0.0.1:1", Models: []string{"m"}, DefaultModel: "m",
		CompressThreshold: 80,
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	res, err := app.InspectContext(ContextCompressRequest{
		ConvId:           "ct-inspect",
		History:          inspectTestHistory(4),
		CompactedSummary: "## 目标\n旧摘要正文",
		Model:            "m",
		MaxContextTokens: 200_000,
	})
	if err != nil {
		t.Fatalf("InspectContext: %v", err)
	}
	if res.Limit != 200_000 {
		t.Errorf("Limit = %d, want 200000(优先用请求里的窗口)", res.Limit)
	}
	if want := int(200_000 * 0.8); res.TriggerTokens != want {
		t.Errorf("TriggerTokens = %d, want %d", res.TriggerTokens, want)
	}
	if res.FixedTokens != res.SystemTokens+res.SchemaTokens || res.SystemTokens <= 0 || res.SchemaTokens <= 0 {
		t.Errorf("固定开销拆分不对: fixed=%d system=%d schema=%d",
			res.FixedTokens, res.SystemTokens, res.SchemaTokens)
	}
	if res.TotalTokens != res.FixedTokens+res.MessageTokens {
		t.Errorf("TotalTokens = %d, want %d", res.TotalTokens, res.FixedTokens+res.MessageTokens)
	}
	// 摘要块 + 摘要后的固定 assistant 确认(EnsureSummaryAck)+ 4 回合 × 2 条 = 10 条
	if res.MessageCount != 10 {
		t.Errorf("MessageCount = %d, want 10", res.MessageCount)
	}
	kinds := make(map[string]int)
	for _, it := range res.Items {
		kinds[it.Kind]++
		if it.Tokens < 0 {
			t.Errorf("%s 的 tokens 不应为负", it.Label)
		}
	}
	if kinds["system"] != 1 || kinds["tools"] != 1 {
		t.Errorf("固定开销项 = %v, want 各 1 条", kinds)
	}
	if kinds["summary"] != 1 {
		t.Errorf("摘要块应单列一条,实际 %v", kinds)
	}
	if kinds["user"] != 4 {
		t.Errorf("用户消息条数 = %d, want 4", kinds["user"])
	}
	// 最后两个回合保底保留,其余可压
	if res.Compactable <= 0 {
		t.Errorf("Compactable = %d, 应大于 0", res.Compactable)
	}
	if res.Retained != res.MessageCount-res.Compactable {
		t.Errorf("Retained = %d, Compactable = %d / 总 %d", res.Retained, res.Compactable, res.MessageCount)
	}
}

// TestInspectContextToolLabels 工具结果按 callId 找回工具名(「工具结果 read」)。
func TestInspectContextToolLabels(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if err := app.SaveConfig(Settings{
		APIServer: "http://127.0.0.1:1", Models: []string{"m"}, DefaultModel: "m",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	history := []agent.ChatMsg{
		{Role: "user", Content: "读一下文件"},
		{
			Role: "assistant",
			ToolCalls: []agent.ToolCall{{
				ID: "call-1", Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{Name: "read", Arguments: `{"path":"a.go"}`},
			}},
		},
		{Role: "tool", ToolCallID: "call-1", Content: "package main\nfunc main(){}"},
	}
	res, err := app.InspectContext(ContextCompressRequest{ConvId: "ct-tools", History: history, Model: "m"})
	if err != nil {
		t.Fatalf("InspectContext: %v", err)
	}
	var toolLabel, asstLabel string
	for _, it := range res.Items {
		switch it.Kind {
		case "tool":
			toolLabel = it.Label
		case "assistant":
			asstLabel = it.Label
		}
	}
	if !strings.Contains(toolLabel, "read") {
		t.Errorf("工具结果标签 = %q, 应带工具名", toolLabel)
	}
	if !strings.Contains(asstLabel, "read") {
		t.Errorf("助手标签 = %q, 应带调用的工具名", asstLabel)
	}
}

// TestInspectContextEmpty 新对话(没有任何消息)标 Empty,并仍有固定开销。
func TestInspectContextEmpty(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if err := app.SaveConfig(Settings{
		APIServer: "http://127.0.0.1:1", Models: []string{"m"}, DefaultModel: "m",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	res, err := app.InspectContext(ContextCompressRequest{ConvId: "ct-empty", Model: "m"})
	if err != nil {
		t.Fatalf("InspectContext: %v", err)
	}
	if !res.Empty || res.MessageCount != 0 {
		t.Errorf("空对话应标 Empty: empty=%v count=%d", res.Empty, res.MessageCount)
	}
	if res.FixedTokens <= 0 {
		t.Error("即使没有消息,system prompt 与工具 schema 的固定开销也应大于 0")
	}
	if _, err := app.InspectContext(ContextCompressRequest{}); err == nil {
		t.Error("缺少对话 id 时应报错")
	}
}
