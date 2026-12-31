package main

import "testing"

// context_compacted 的摘要与覆盖条数要各自独立回写(ACP 会话跨轮记账):
// 摘要生成失败时 CoveredCount 依然有效(那段历史已丢弃),不能因为 Summary 为空
// 就整条忽略 —— 否则覆盖进度停在旧值,下一轮会把同一段旧对话再压一遍。
func TestACPContextCompactedUpdatesCoverageIndependently(t *testing.T) {
	h := newACPHost(&App{})
	s := &acpSession{id: "acp-cover", summary: "旧摘要", covered: 2}

	// 摘要为空但覆盖条数有效:只推进覆盖计数,摘要沿用旧的
	h.handleEvent(s, nil, StreamEvent{Kind: "context_compacted", CoveredCount: 3})
	if s.covered != 5 {
		t.Errorf("covered = %d, want 5(摘要失败也要累加覆盖条数)", s.covered)
	}
	if s.summary != "旧摘要" {
		t.Errorf("summary = %q, 摘要为空时应保留旧摘要", s.summary)
	}

	// 下一次压缩带新摘要:摘要被替换、覆盖累加
	h.handleEvent(s, nil, StreamEvent{Kind: "context_compacted", Summary: "新摘要", CoveredCount: 4})
	if s.covered != 9 || s.summary != "新摘要" {
		t.Errorf("covered=%d summary=%q, want 9 / 新摘要", s.covered, s.summary)
	}

	// 仅提示(无摘要、无覆盖):不得改动会话状态
	h.handleEvent(s, nil, StreamEvent{Kind: "context_compacted", Content: "正在压缩…"})
	if s.covered != 9 || s.summary != "新摘要" {
		t.Errorf("纯提示事件改动了状态: covered=%d summary=%q", s.covered, s.summary)
	}
}
