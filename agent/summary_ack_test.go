package agent

import (
	"strings"
	"testing"
)

// 摘要块后面紧跟一条固定 assistant 确认(见 agent.SummaryAckPrompt):
// 摘要块与本轮/最近回合的用户消息必须是两条独立消息,不能靠 \n\n 拼接 ——
// 拼接会让模型把历史纪要与当前指令读成同一个人说的同一段话。
func TestMergeAdjacentUsersKeepsSummaryBlock(t *testing.T) {
	msgs := []map[string]any{
		SummaryBlock("早期摘要"),
		SummaryAckMessage(),
		{"role": "user", "content": "新问题"},
		{"role": "user", "content": "追问"},
	}
	out := MergeAdjacentUsers(msgs)
	if len(out) != 3 {
		t.Fatalf("合并后消息数 = %d, want 3(摘要块 / ack / 合并后的两条真实用户消息), got %v", len(out), out)
	}
	if !IsSummaryBlock(out[0]) {
		t.Errorf("首条应为摘要块, got %v", out[0])
	}
	if strings.Contains(out[0]["content"].(string), "新问题") {
		t.Errorf("摘要块不得被合并进用户消息, got %q", out[0]["content"])
	}
	if !IsSummaryAck(out[1]) {
		t.Errorf("第 2 条应为固定 assistant 确认, got %v", out[1])
	}
	// 真实用户之间的连续 user 仍按既有行为合并
	if out[2]["content"] != "新问题\n\n追问" {
		t.Errorf("两条真实用户消息应合并, got %q", out[2]["content"])
	}
}

// 摘要块单独出现(旧数据/旧格式)且后面紧跟 user 时:EnsureSummaryAck 补一条;
// 已有 ack 时幂等;后面本来就紧跟 assistant 时不插(否则连续 assistant)。
func TestEnsureSummaryAck(t *testing.T) {
	plain := []map[string]any{
		SummaryBlock("早期摘要"),
		{"role": "user", "content": "新问题"},
	}
	out := EnsureSummaryAck(plain)
	if len(out) != 3 || !IsSummaryAck(out[1]) {
		t.Fatalf("应在摘要块之后补入 ack, got %v", out)
	}
	if again := EnsureSummaryAck(out); len(again) != 3 {
		t.Fatalf("已有 ack 时应幂等, got %v", again)
	}
	// 摘要块后面已是 assistant(历史截断切在回合中间):不插,保持 assistant 交替
	withAssistant := []map[string]any{
		SummaryBlock("早期摘要"),
		{"role": "assistant", "content": "旧回复"},
	}
	got := EnsureSummaryAck(withAssistant)
	if len(got) != 2 || got[1]["content"] != "旧回复" {
		t.Fatalf("摘要块后已是 assistant 时不应插入 ack, got %v", got)
	}
	// 无摘要块:原样返回
	noSummary := []map[string]any{{"role": "user", "content": "q"}}
	if got := EnsureSummaryAck(noSummary); len(got) != 1 {
		t.Fatalf("无摘要块时不应插入 ack, got %v", got)
	}
	if got := EnsureSummaryAck(nil); len(got) != 0 {
		t.Fatalf("空序列不应插入 ack, got %v", got)
	}
}

// 摘要块正文去首尾空白:摘要内容变化会打穿 prompt cache,两处构造
// (组装与压缩写回)必须走同一个构造函数。
func TestSummaryBlockShape(t *testing.T) {
	b := SummaryBlock("  摘要正文 \n")
	if !IsSummaryBlock(b) {
		t.Errorf("构造出的消息应被识别为摘要块, got %v", b)
	}
	if b["content"] != SummaryMsgPrefix+"\n摘要正文" {
		t.Errorf("摘要块正文格式不符, got %q", b["content"])
	}
	if IsSummaryBlock(SummaryAckMessage()) || !IsSummaryAck(SummaryAckMessage()) {
		t.Error("ack 消息不应被识别为摘要块")
	}
}

// 摘要 + 图片:ack 插在摘要块与 vision 数组消息之间,数组不被字符串拼接破坏。
func TestBuildAgentMessagesWithMediaSummaryAck(t *testing.T) {
	imgs := []VisionImage{{Name: "a.png", DataURI: "data:image/png;base64,AA"}}
	msgs := BuildAgentMessagesWithMedia(nil, "早期摘要", 0, "看看这张图", imgs, nil)
	if len(msgs) != 3 {
		t.Fatalf("消息数 = %d, want 3(摘要块 + ack + vision 数组消息), got %v", len(msgs), msgs)
	}
	if !IsSummaryBlock(msgs[0]) || !IsSummaryAck(msgs[1]) {
		t.Fatalf("前两条应为摘要块与 ack, got %v", msgs[:2])
	}
	parts, ok := msgs[2]["content"].([]map[string]any)
	if !ok {
		t.Fatalf("最后一条应是 vision content 数组, got %T", msgs[2]["content"])
	}
	if len(parts) == 0 {
		t.Error("vision 数组不应为空")
	}
}
