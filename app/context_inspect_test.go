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

// TestInspectContextLabelsNotDuplicated 标签不与类型徽标重复:
// 徽标已写明「用户 / 助手 / 工具结果」,label 只带徽标说不了的信息(工具名、调用清单)。
func TestInspectContextLabelsNotDuplicated(t *testing.T) {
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
		{Role: "tool", ToolCallID: "call-1", Content: "package main"},
		{Role: "assistant", Content: "读完了"},
	}
	res, err := app.InspectContext(ContextCompressRequest{ConvId: "ct-labels", History: history, Model: "m"})
	if err != nil {
		t.Fatalf("InspectContext: %v", err)
	}
	badge := map[string]string{
		"system": "系统", "tools": "工具", "summary": "摘要",
		"user": "用户", "assistant": "助手", "tool": "工具结果",
	}
	for _, it := range res.Items {
		if it.Label == "" {
			continue
		}
		// 允许「调用 read」这种补充,但不允许把徽标文字再写一遍
		if it.Label == badge[it.Kind] || strings.HasPrefix(it.Label, badge[it.Kind]+" ") {
			t.Errorf("label %q 与类型徽标 %q 重复(类型徽标已由前端渲染)", it.Label, badge[it.Kind])
		}
	}
	for _, it := range res.Items {
		if it.Kind == "user" && it.Label != "" {
			t.Errorf("用户消息的 label 应为空(徽标已写「用户」),实际 %q", it.Label)
		}
	}
}

// TestInspectContextDetail 详情与清单同源:下标一一对应,全文比预览完整。
func TestInspectContextDetail(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if err := app.SaveConfig(Settings{
		APIServer: "http://127.0.0.1:1", Models: []string{"m"}, DefaultModel: "m",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	long := strings.Repeat("工具结果正文。", 60) // 超过预览长度(160 字符),详情仍应是全文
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
		{Role: "tool", ToolCallID: "call-1", Content: long},
	}
	req := ContextCompressRequest{ConvId: "ct-detail", History: history, Model: "m"}
	res, err := app.InspectContext(req)
	if err != nil {
		t.Fatalf("InspectContext: %v", err)
	}
	for i, it := range res.Items {
		d, err := app.InspectContextDetail(req, i)
		if err != nil {
			t.Fatalf("InspectContextDetail(%d): %v", i, err)
		}
		if d.Kind != it.Kind || d.Label != it.Label || d.Index != i {
			t.Errorf("第 %d 项详情与清单不一致: detail=%+v item=%+v", i, d, it)
		}
		if strings.TrimSpace(d.Text) == "" {
			t.Errorf("第 %d 项(%s)详情为空", i, it.Kind)
		}
	}
	// 工具结果项:详情是全文,预览是被截断的一行
	var toolIdx = -1
	for i, it := range res.Items {
		if it.Kind == "tool" {
			toolIdx = i
		}
	}
	if toolIdx < 0 {
		t.Fatal("清单里没有工具结果项")
	}
	d, err := app.InspectContextDetail(req, toolIdx)
	if err != nil {
		t.Fatalf("InspectContextDetail: %v", err)
	}
	if d.Text != long {
		t.Errorf("工具结果详情应是全文(%d 字),实际 %d 字", len([]rune(long)), len([]rune(d.Text)))
	}
	if d.Truncated {
		t.Error("正常长度的结果不该标截断")
	}
	if _, err := app.InspectContextDetail(req, 9999); err == nil {
		t.Error("越界下标应报错")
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
