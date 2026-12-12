package compact

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 假 LLM:按脚本返回响应,并记录收到的消息 ================= */

type fakeLLM struct {
	turns []Response
	i     int
	seen  [][]map[string]any // 每次调用收到的 messages 快照(深拷贝字符串内容)
}

func (f *fakeLLM) Chat(_ context.Context, _ string, messages []map[string]any, _ []map[string]any, _ int) (Response, error) {
	snap := make([]map[string]any, len(messages))
	for i, m := range messages {
		c := m["content"]
		cp := map[string]any{"role": m["role"], "content": c}
		if id, ok := m["tool_call_id"]; ok {
			cp["tool_call_id"] = id
		}
		snap[i] = cp
	}
	f.seen = append(f.seen, snap)
	if f.i >= len(f.turns) {
		return Response{}, nil
	}
	r := f.turns[f.i]
	f.i++
	return r, nil
}

// toolCall 构造一轮「带工具调用」的模型响应。
func toolCall(id, name, args string) Response {
	return Response{
		Message: map[string]any{
			"role":    "assistant",
			"content": "",
			"tool_calls": []map[string]any{{
				"id": id, "type": "function",
				"function": map[string]any{"name": name, "arguments": args},
			}},
		},
		ToolCalls: []ToolCall{{ID: id, Name: name, Arguments: args}},
	}
}

// plain 构造一轮「纯文本、无工具调用」的模型响应。
func plain(text string) Response {
	return Response{Message: map[string]any{"role": "assistant", "content": text}}
}

// TestRunAgentLogsActualUsage 上游回报的实际用量要出现在过程日志里:
// 用户明确要求界面的过程日志能看见「模型输出了什么、消耗了多少 token」。
func TestRunAgentLogsActualUsage(t *testing.T) {
	sb, _ := newTestSandbox(t)
	llm := &fakeLLM{turns: []Response{{
		Message:          map[string]any{"role": "assistant", "content": "我先看看"},
		PromptTokens:     1234,
		CompletionTokens: 56,
	}}}
	var logs []string
	_, err := Run(t.Context(), Config{
		LLM: llm, Sandbox: sb, Task: "task", StallRounds: 1,
		OnEvent: func(ev Event) {
			if ev.Kind == "log" {
				logs = append(logs, ev.Text)
			}
		},
	})
	if err == nil {
		t.Fatal("没有产物应返回错误")
	}
	hit := false
	for _, l := range logs {
		if strings.Contains(l, "◂ 输出:我先看看") && strings.Contains(l, "用量 in 1.2k / out 56 tokens") {
			hit = true
		}
	}
	if !hit {
		t.Errorf("过程日志里缺少实际用量: %v", logs)
	}
}

// writeBlood 构造写产物文件的调用。
func writeChapter(content string) Response {
	b, _ := json.Marshal(map[string]any{"path": "out/" + chapterFileName, "content": content})
	return toolCall("w-"+content[:min(4, len(content))], "write", string(b))
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// seedInput 在沙箱 input/ 里放一个段文件(足够长,能触发占位)。
func seedInput(t *testing.T, sb *Sandbox, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(sb.Archive, name), []byte(body), 0o644); err != nil {
		t.Fatalf("写入测试段失败: %v", err)
	}
}

// TestRunAgentHappyPath 读段 → 写笔记 → 写产物,一次通过。
func TestRunAgentHappyPath(t *testing.T) {
	sb, _ := newTestSandbox(t)
	cov := NewCoverage()
	seedInput(t, sb, "0001.md", strings.Repeat("重要的历史内容\n", 100))
	llm := &fakeLLM{turns: []Response{
		toolCall("r1", "read", `{"path":"input/0001.md"}`),
		toolCall("w1", "write", `{"path":"notes/0001.md","content":"要点:用户要求不要动 X"}`),
		writeChapter(`{"goal":"g","facts":["f"]}`),
	}}
	var events []string
	res, err := Run(t.Context(), Config{
		LLM: llm, Sandbox: sb, Coverage: cov,
		System: "system", Task: "task", MaxTokens: 2000,
		ReadFiles: []string{"input/0001.md"},
		Validate: func(s string) error {
			if !strings.Contains(s, "goal") {
				return errors.New("缺 goal")
			}
			return nil
		},
		OnEvent: func(e Event) { events = append(events, e.Kind) },
	})
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	if !strings.Contains(res.Chapter, `"goal"`) {
		t.Errorf("产物 = %q", res.Chapter)
	}
	if len(res.Reads) != 1 || res.Reads[0] != "input/0001.md" {
		t.Errorf("Reads = %v, want [input/0001.md]", res.Reads)
	}
	// 读完即占位:第 3 次调用(写笔记那轮)里,read 的 tool 结果应已被占位
	if len(llm.seen) < 3 {
		t.Fatalf("调用次数 = %d, want ≥ 3", len(llm.seen))
	}
	third := llm.seen[2]
	var readMsg string
	for _, m := range third {
		if r, _ := m["role"].(string); r == "tool" && m["tool_call_id"] == "r1" {
			readMsg = contentString(m)
		}
	}
	if !strings.Contains(readMsg, "已移出上下文") {
		t.Errorf("读完的段应在下一轮被占位, got %q", readMsg)
	}
	if len(events) == 0 {
		t.Error("应有进度事件")
	}
}

// 只读了一页的 read 结果不能占位:尾部的续读提示是模型唯一的分页线索,
// 占位掉就等于骗它「这段已读完」——大段从此永远读不完(产物校验要求每段读到结尾)。
func TestRunAgentKeepsPartialRead(t *testing.T) {
	sb, _ := newTestSandbox(t)
	cov := NewCoverage()
	// 每行 100 字 × 800 行,远超单页预算(readPageChars)
	seedInput(t, sb, "0001.md", strings.Repeat(strings.Repeat("段", 100)+"\n", 800))
	llm := &fakeLLM{turns: []Response{
		toolCall("r1", "read", `{"path":"input/0001.md"}`),
		writeChapter(`{"goal":"g"}`),
	}}
	_, _ = Run(t.Context(), Config{
		LLM: llm, Sandbox: sb, Coverage: cov,
		System: "system", Task: "task", MaxTokens: 2000,
		ReadFiles:   []string{"input/0001.md"},
		Validate:    func(string) error { return nil },
		StallRounds: 1,
	})
	if len(llm.seen) < 2 {
		t.Fatalf("调用次数 = %d, want ≥ 2", len(llm.seen))
	}
	var readMsg string
	for _, m := range llm.seen[1] {
		if r, _ := m["role"].(string); r == "tool" && m["tool_call_id"] == "r1" {
			readMsg = contentString(m)
		}
	}
	if !strings.Contains(readMsg, readMoreHint) {
		t.Errorf("未读完的 read 结果被占位了(模型再也看不到续读提示): %q", shortText(readMsg, 200))
	}
}

// TestRunAgentValidationFeedback 产物不合格时把错误回填,改到达标才结束。
func TestRunAgentValidationFeedback(t *testing.T) {
	sb, _ := newTestSandbox(t)
	llm := &fakeLLM{turns: []Response{
		writeChapter(`{"bad":true}`),
		writeChapter(`{"goal":"g"}`),
	}}
	calls := 0
	res, err := Run(t.Context(), Config{
		LLM: llm, Sandbox: sb, Task: "task", Validate: func(s string) error {
			calls++
			if !strings.Contains(s, "goal") {
				return errors.New("缺 goal 字段")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	if calls < 2 {
		t.Errorf("校验次数 = %d, want ≥2(第一次不合格应回填)", calls)
	}
	if !strings.Contains(res.Chapter, "goal") {
		t.Errorf("最终产物 = %q", res.Chapter)
	}
	// 不合格的那一轮,tool 结果里应带着错误说明
	found := false
	for _, m := range llm.seen[1] {
		if r, _ := m["role"].(string); r == "tool" && strings.Contains(contentString(m), "产物校验未通过") {
			found = true
		}
	}
	if !found {
		t.Error("校验失败的原因应回填给子 agent")
	}
}

// TestRunAgentStalled 模型反复不调工具且没有产物 → 停滞退出,不无限循环。
func TestRunAgentStalled(t *testing.T) {
	sb, _ := newTestSandbox(t)
	llm := &fakeLLM{}
	for i := 0; i < 50; i++ {
		llm.turns = append(llm.turns, plain("我想想"))
	}
	_, err := Run(t.Context(), Config{LLM: llm, Sandbox: sb, Task: "task", StallRounds: 3})
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("应返回 ErrStalled, got %v", err)
	}
}

// TestRunAgentStallDisabled 负的 StallRounds = 关闭停滞判定:连续多轮毫无进展也不自行结束,
// 只有 ctx 取消才收尾(用户要求「先把阈值拉到无穷大,看真实过程」)。
func TestRunAgentStallDisabled(t *testing.T) {
	sb, _ := newTestSandbox(t)
	ctx, cancel := context.WithCancel(t.Context())
	llm := &fakeLLM{}
	for i := 0; i < 50; i++ {
		llm.turns = append(llm.turns, plain("我想想"))
	}
	var logs []string
	_, err := Run(ctx, Config{
		LLM: llm, Sandbox: sb, Task: "task", StallRounds: -1,
		OnEvent: func(ev Event) {
			if ev.Kind == "log" {
				logs = append(logs, ev.Text)
			}
			// 跑到第 8 轮由外部取消:验证「不会自己按停滞退出」
			if len(llm.seen) >= 8 {
				cancel()
			}
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("关闭停滞判定后应一直跑到取消, got %v", err)
	}
	if len(llm.seen) < 8 {
		t.Fatalf("关闭停滞判定后轮数 = %d, want ≥8", len(llm.seen))
	}
	// 过程日志:请求 / 输出 两类行都要有(界面下半部分就是靠它们)
	hasReq, hasOut := false, false
	for _, l := range logs {
		if strings.Contains(l, "▸ 请求") {
			hasReq = true
		}
		if strings.Contains(l, "◂") {
			hasOut = true
		}
	}
	if !hasReq || !hasOut {
		t.Errorf("过程日志缺少请求/输出行: %v", logs)
	}
}

func TestRunAgentCancel(t *testing.T) {
	sb, _ := newTestSandbox(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	llm := &fakeLLM{turns: []Response{plain("x")}}
	if _, err := Run(ctx, Config{LLM: llm, Sandbox: sb, Task: "task"}); err == nil {
		t.Fatal("已取消的 ctx 应立即返回错误")
	}
	if llm.i != 0 {
		t.Error("取消后不应再调用模型")
	}
}

// TestRunAgentCheckpointOnThreshold 越过与主 agent 同一阈值时,更早的长工具结果被占位化。
func TestRunAgentCheckpointOnThreshold(t *testing.T) {
	sb, _ := newTestSandbox(t)
	seedInput(t, sb, "0001.md", strings.Repeat("很长的历史内容\n", 500))
	llm := &fakeLLM{turns: []Response{
		toolCall("r1", "read", `{"path":"input/0001.md"}`),
		toolCall("g1", "grep", `{"pattern":"历史"}`),
		plain("done"),
	}}
	_, err := Run(t.Context(), Config{
		LLM: llm, Sandbox: sb, Task: "task",
		CtxLimit: 2000, ThresholdPct: 50, // 极小窗口,必然触发 checkpoint
		StallRounds: 3,
	})
	if err == nil {
		t.Skip("未触发停滞也无妨,本用例只关心占位是否发生")
	}
	// 第三次调用的历史里应出现「旧工具结果已清理」
	found := false
	for _, m := range llm.seen[len(llm.seen)-1] {
		if strings.Contains(contentString(m), "旧工具结果已清理") || strings.Contains(contentString(m), "已移出上下文") {
			found = true
		}
	}
	if !found {
		t.Error("越过阈值后更早的工具结果应被占位化")
	}
}
