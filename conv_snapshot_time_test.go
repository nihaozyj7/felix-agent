package main

/* ================= 对话快照的「最后活动时刻」 =================
 *
 * 快照 Time 会被前端 LoadConversation 回填成历史栏的显示时间与排序键(updatedAt),
 * 而前端每次启动都会把所有对话各保存一次(加载完都换了对象引用)。所以 Time 必须取
 * 「这段对话最后一次活动的时刻」(由前端按 updatedAt 传入),不能写成保存瞬间 ——
 * 否则每次开机就把全部对话的时间刷成同一个开机时刻,历史栏时间全一样。
 */

import (
	"encoding/json"
	"regexp"
	"testing"
)

// TestSaveConversationUsesGivenActivityTime 传入的活动时刻原样落盘,不被写盘瞬间覆盖。
func TestSaveConversationUsesGivenActivityTime(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-snapshot-time"
	msgs := json.RawMessage(`[{"role":"user","content":"hi"}]`)

	if r := a.SaveConversation(conv, "标题", "", "2026-12-01 09:30", msgs); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	if got := a.LoadConversation(conv); got.Time != "2026-12-01 09:30" {
		t.Fatalf("快照 Time = %q, 期望前端传入的活动时刻", got.Time)
	}

	/* 再次保存(模拟启动后的全量补写):活动时刻没变时 Time 也不该变 */
	if r := a.SaveConversation(conv, "标题", "", "2026-12-01 09:30", msgs); !r.Ok {
		t.Fatalf("二次保存失败: %+v", r)
	}
	if got := a.LoadConversation(conv); got.Time != "2026-12-01 09:30" {
		t.Fatalf("重复保存后 Time = %q, 期望保持不动", got.Time)
	}
}

// TestSaveConversationFallsBackToNow 不知道活动时刻(savedAt 空)时才按写入时刻记。
func TestSaveConversationFallsBackToNow(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-snapshot-now"

	if r := a.SaveConversation(conv, "标题", "", "", json.RawMessage(`[{"role":"user","content":"hi"}]`)); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	got := a.LoadConversation(conv)
	if !regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$`).MatchString(got.Time) {
		t.Fatalf("空 savedAt 时应按写入时刻记,实际 Time = %q", got.Time)
	}
}
