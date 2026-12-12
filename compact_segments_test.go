package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// userMsg / assistantMsg / toolMsg 构造测试消息。
func userMsg(s string) map[string]any { return map[string]any{"role": "user", "content": s} }
func assistantMsg(s string) map[string]any {
	return map[string]any{"role": "assistant", "content": s}
}
func toolRoundTrip(id, result string) []map[string]any {
	return []map[string]any{
		{"role": "assistant", "content": "", "tool_calls": []agent.ToolCall{{
			ID: id, Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "read", Arguments: `{"path":"a.go"}`},
		}}},
		{"role": "tool", "tool_call_id": id, "content": result},
	}
}

// TestAp plyCompactSummaryWithPriorSummary 有旧摘要块时,段下标仍是整段绝对下标:
// 写回必须精确删掉被压段(旧摘要块 + 最早的回合),而不是错位删到别的消息。
func TestApplyCompactSummaryWithPriorSummary(t *testing.T) {
	msgs := []map[string]any{
		agent.SummaryBlock(strings.Repeat("旧摘要正文。", 200)), agent.SummaryAckMessage(),
		userMsg("回合一:" + strings.Repeat("需求。", 100)), assistantMsg("回复一"),
		userMsg("回合二"), assistantMsg("回复二"),
		userMsg("回合三"), assistantMsg("回复三"),
	}
	segs, keepFrom := buildCompactSegments(msgs)
	if len(segs) != 2 {
		t.Fatalf("段数 = %d, want 2(旧摘要 + 最早回合)", len(segs))
	}
	if keepFrom != 4 {
		t.Errorf("keepFrom = %d, want 4(最近两个回合保留)", keepFrom)
	}
	removed, covered, _ := applyCompactSummary(context.Background(), &msgs, segs, "新摘要正文")
	if removed != 4 {
		t.Errorf("删除条数 = %d, want 4(旧摘要块 + 确认 + 最早回合两条)", removed)
	}
	if covered != 2 {
		t.Errorf("覆盖前端条数 = %d, want 2(一条 user + 一条纯文本 assistant)", covered)
	}
	if !isSummaryMessage(msgs[0]) {
		t.Fatal("写回后首条应是新摘要块")
	}
	if c, _ := msgs[0]["content"].(string); !strings.Contains(c, "新摘要正文") {
		t.Errorf("摘要块内容 = %q", c)
	}
	// 保留段原样留着(回合二、回合三)
	var kept []string
	for _, m := range msgs[2:] {
		if s, ok := m["content"].(string); ok {
			kept = append(kept, s)
		}
	}
	if len(kept) != 4 || !strings.Contains(strings.Join(kept, ","), "回合三") {
		t.Errorf("保留内容 = %v", kept)
	}
}

// TestBuildCompactSegmentsKeepsRecentTurns 最近 compactKeepTurns 个回合原样保留,
// 更早的回合各自成段。
func TestBuildCompactSegmentsKeepsRecentTurns(t *testing.T) {
	var msgs []map[string]any
	for i := 0; i < 5; i++ {
		msgs = append(msgs, userMsg("回合内容"))
		msgs = append(msgs, assistantMsg("回复"))
	}
	segs, keepFrom := buildCompactSegments(msgs)
	if len(segs) != 5-compactKeepTurns {
		t.Fatalf("段数 = %d, want %d", len(segs), 5-compactKeepTurns)
	}
	if keepFrom != (5-compactKeepTurns)*2 {
		t.Errorf("keepFrom = %d, want %d", keepFrom, (5-compactKeepTurns)*2)
	}
	for _, s := range segs {
		if s.Kind != "turn" {
			t.Errorf("Kind = %q, want turn", s.Kind)
		}
		if s.ID == "" || len(s.ID) != 8 {
			t.Errorf("段 ID = %q, want 8 位哈希", s.ID)
		}
	}
}

// TestBuildCompactSegmentsSingleTurn 单回合长循环:把当前回合前半段切出来,
// 尾部 compactIntraTurnKeepMsgs 条保留原文。
func TestBuildCompactSegmentsSingleTurn(t *testing.T) {
	msgs := []map[string]any{userMsg("长任务")}
	for i := 0; i < 40; i++ {
		msgs = append(msgs, toolRoundTrip("c"+string(rune('a'+i%26)), strings.Repeat("x", 100))...)
	}
	segs, keepFrom := buildCompactSegments(msgs)
	if len(segs) != 1 {
		t.Fatalf("段数 = %d, want 1", len(segs))
	}
	wantKeep := len(msgs) - compactIntraTurnKeepMsgs
	if keepFrom != wantKeep {
		t.Errorf("keepFrom = %d, want %d(尾部 %d 条必须保留)", keepFrom, wantKeep, compactIntraTurnKeepMsgs)
	}
	if segs[0].To != keepFrom-1 {
		t.Errorf("段结束下标 = %d, want %d", segs[0].To, keepFrom-1)
	}
}

// TestBuildCompactSegmentsPriorSummary 旧摘要块单独成段,并与正文分开。
func TestBuildCompactSegmentsPriorSummary(t *testing.T) {
	msgs := []map[string]any{
		agent.SummaryBlock("旧摘要正文"),
		agent.SummaryAckMessage(),
		userMsg("新回合"),
		assistantMsg("回复"),
	}
	segs, keepFrom := buildCompactSegments(msgs)
	if len(segs) == 0 {
		t.Fatal("应至少有一个段")
	}
	if segs[0].Kind != "prior-summary" {
		t.Errorf("首段 Kind = %q, want prior-summary", segs[0].Kind)
	}
	if !strings.Contains(segs[0].body, "旧摘要正文") {
		t.Errorf("prior-summary 段应含旧摘要原文, got %q", segs[0].body)
	}
	// 摘要块 + 确认 + 2 条正文 = 4 条;最近 2 回合即 2 条正文 → 全部保留
	if keepFrom != 2 {
		t.Errorf("keepFrom = %d, want 2", keepFrom)
	}
}

// TestCompactSegmentHashStable 同一内容两次切分得到同一 ID(笔记复用依赖它)。
func TestCompactSegmentHashStable(t *testing.T) {
	mk := func() []map[string]any {
		return []map[string]any{
			userMsg("最早的回合"), assistantMsg("回复一"),
			userMsg("第二个回合"), assistantMsg("回复二"),
			userMsg("最新的回合"), assistantMsg("回复三"),
		}
	}
	a, _ := buildCompactSegments(mk())
	b, _ := buildCompactSegments(mk())
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("段数 = %d/%d, want 1/1", len(a), len(b))
	}
	if a[0].ID != b[0].ID {
		t.Errorf("同内容哈希不一致: %q vs %q", a[0].ID, b[0].ID)
	}
	// 内容变了,ID 必须变
	c, _ := buildCompactSegments([]map[string]any{
		userMsg("最早的回合改了"), assistantMsg("回复一"),
		userMsg("第二个回合"), assistantMsg("回复二"),
		userMsg("最新的回合"), assistantMsg("回复三"),
	})
	if len(c) == 1 && c[0].ID == a[0].ID {
		t.Error("内容不同时哈希不应相同")
	}
}

// TestRenderCompactSegmentNoTruncation 落盘素材不截断:长工具结果完整保留。
func TestRenderCompactSegmentNoTruncation(t *testing.T) {
	long := strings.Repeat("完整内容", 5000) // 2 万字符,远超旧的 300/800 裁剪
	msgs := []map[string]any{userMsg("任务")}
	msgs = append(msgs, toolRoundTrip("c1", long)...)
	body := renderCompactSegment(msgs, 0, len(msgs)-1)
	if !strings.Contains(body, long) {
		t.Errorf("段渲染应完整保留工具结果(长度 %d),实际长度 %d", len([]rune(long)), len([]rune(body)))
	}
	if !strings.Contains(body, "read") {
		t.Error("段渲染应保留工具调用的名字与参数")
	}
}

// TestWriteCompactArchive 段落盘成哈希命名文件,并写 manifest。
func TestWriteCompactArchive(t *testing.T) {
	root := t.TempDir()
	msgs := []map[string]any{
		userMsg("内容甲"), assistantMsg("回复甲"),
		userMsg("内容乙"), assistantMsg("回复乙"),
		userMsg("内容丙"), assistantMsg("回复丙"),
	}
	segs, _ := buildCompactSegments(msgs)
	if len(segs) == 0 {
		t.Fatal("应至少切出一个段")
	}
	dir, err := writeCompactArchive(root, segs)
	if err != nil {
		t.Fatalf("writeCompactArchive: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, segs[0].ID+".md"))
	if err != nil {
		t.Fatalf("段文件未落盘: %v", err)
	}
	if !strings.Contains(string(body), "内容甲") {
		t.Errorf("段文件内容 = %q", string(body))
	}
	data, err := os.ReadFile(filepath.Join(dir, "segments.json"))
	if err != nil {
		t.Fatalf("manifest 未落盘: %v", err)
	}
	var m struct {
		Segments []compactSegmentInfo `json:"segments"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest 解析失败: %v", err)
	}
	if len(m.Segments) != 1 || m.Segments[0].ID != segs[0].ID {
		t.Errorf("manifest 段 = %+v", m.Segments)
	}
	if m.Segments[0].Lines <= 0 || m.Segments[0].Tokens <= 0 {
		t.Errorf("manifest 段缺少行数/token: %+v", m.Segments[0])
	}
}

// TestPruneCompactNotes 只保留当前段引用的笔记。
func TestPruneCompactNotes(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, n := range []string{"keep.md", "stale.md"} {
		if err := os.WriteFile(filepath.Join(notes, n), []byte("x"), 0o644); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
	}
	pruneCompactNotes(root, []compactSegment{{ID: "keep"}})
	if _, err := os.Stat(filepath.Join(notes, "keep.md")); err != nil {
		t.Error("在用笔记不应被删除")
	}
	if _, err := os.Stat(filepath.Join(notes, "stale.md")); err == nil {
		t.Error("不再被引用的笔记应被删除")
	}
}

// TestCompactRollbackWhenInflated 压缩后占用没下降时回滚、历史保持原样:
// 摘要写得比原文还长(或原文本就短)时,拿更大的上下文继续跑是最差结局。
func TestCompactRollbackWhenInflated(t *testing.T) {
	msgs := []map[string]any{
		userMsg("需求A"), assistantMsg("好"),
		userMsg("需求B"), assistantMsg("好"),
		userMsg("需求C"), assistantMsg("好"),
	}
	segs, _ := buildCompactSegments(msgs)
	if len(segs) != 1 {
		t.Fatalf("测试前置:段数 = %d, want 1", len(segs))
	}
	orig := len(msgs)
	removed, covered, applied := applyCompactSummary(context.Background(), &msgs, segs,
		strings.Repeat("很长的摘要正文。", 2000))
	if !applied.Inflated || removed != 0 || covered != 0 {
		t.Fatalf("inflated=%v removed=%d covered=%d, want true/0/0", applied.Inflated, removed, covered)
	}
	if applied.AfterTokens != applied.BeforeTokens {
		t.Errorf("回滚后 AfterTokens(%d) 应等于 BeforeTokens(%d)", applied.AfterTokens, applied.BeforeTokens)
	}
	if len(msgs) != orig {
		t.Errorf("回滚后消息条数 = %d, want %d", len(msgs), orig)
	}
	if c, _ := msgs[0]["content"].(string); c != "需求A" {
		t.Errorf("回滚后首条消息被改动:%q", c)
	}
}

// 摘要是对过程的改写,用户自己说的话(硬约束、偏好、否定项)不能被改写或省略,
// 否则接手方会按错的前提做事。摘要块虽然也是 user 角色,但不是用户原话。
func TestPreserveUserVerbatim(t *testing.T) {
	removed := []map[string]any{
		userMsg("第一轮:不要动 prompts/base 段"),
		assistantMsg("好的"),
		agent.SummaryBlock("(旧摘要,不该被当成用户原话)"),
		userMsg("第二轮:用中文回答"),
	}
	got, n := preserveUserVerbatim("", removed, compactUserKeepMaxTokens)
	if n != 2 {
		t.Errorf("保留条数 = %d, want 2", n)
	}
	if n != 2 {
		t.Errorf("保留条数 = %d, want 2", n)
	}
	if !strings.Contains(got, "不要动 prompts/base 段") || !strings.Contains(got, "用中文回答") {
		t.Fatalf("用户原话未逐字保留:\n%s", got)
	}
	if strings.Contains(got, "旧摘要,不该被当成用户原话") {
		t.Error("摘要块不应被当成用户原话保留")
	}
	if i, j := strings.Index(got, "第一轮"), strings.Index(got, "第二轮"); i < 0 || j < 0 || i > j {
		t.Errorf("保留的原话应按时间顺序: %d, %d", i, j)
	}
	// 预算紧时只留最新的原话(越近的原话越可能仍约束当前任务)
	tight, _ := preserveUserVerbatim("", removed, 12)
	if strings.Contains(tight, "不要动 prompts/base 段") && !strings.Contains(tight, "用中文回答") {
		t.Errorf("预算不足时应优先保留最新的用户原话:\n%s", tight)
	}
	if s, _ := preserveUserVerbatim("", removed, 0); s != "" {
		t.Error("预算为 0 时不应保留任何原话")
	}
	// 已有正文逐字包含的原话不再重复追加(确定性瘦身产物里本就含用户原文)
	if got, _ := preserveUserVerbatim("第二轮:用中文回答", removed, compactUserKeepMaxTokens); got == "" {
		t.Error("未包含的那条原话仍应保留")
	} else if strings.Contains(got, "用中文回答") {
		t.Errorf("已包含的原话不应重复追加:\n%s", got)
	}
}
