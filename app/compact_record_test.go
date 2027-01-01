package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"felix/agent"
)

// TestCompactHistoryRecord 记录文件:追加、倒序读取、坏行跳过。
func TestCompactHistoryRecord(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	if got := app.CompactHistory("no-such-conv"); len(got) != 0 {
		t.Errorf("无记录时应返回空,实际 %d 条", len(got))
	} else if got == nil {
		/* 必须是非 nil 空切片:nil 序列化成 JSON 的 null,前端 `history.length`
		 * 会抛异常,整个上下文弹层被 Vue 换成注释节点(面板消失且之后点不开) */
		t.Error("无记录时应返回空切片而不是 nil")
	}
	appendCompactRecord("rec-1", CompactRecord{Mode: compactModeDigest, BeforeTokens: 1000, AfterTokens: 200, Segments: 3})
	appendCompactRecord("rec-1", CompactRecord{Mode: compactModeOneShot, BeforeTokens: 2000, AfterTokens: 300, Model: "m"})
	// 空 convId 不写字
	appendCompactRecord("", CompactRecord{Mode: compactModeDigest})

	got := app.CompactHistory("rec-1")
	if len(got) != 2 {
		t.Fatalf("记录条数 = %d, want 2", len(got))
	}
	if got[0].Mode != compactModeOneShot || got[1].Mode != compactModeDigest {
		t.Errorf("应按时间倒序返回,实际 %q, %q", got[0].Mode, got[1].Mode)
	}
	if got[0].At == "" {
		t.Error("记录应带完成时刻")
	}
	// 另一个对话的记录不应串号
	if other := app.CompactHistory("rec-2"); len(other) != 0 {
		t.Errorf("对话间记录串号: %d 条", len(other))
	}
}

// TestCompactWritesHistoryRecord 真正走一次自动压缩,记录里要有前后占用与方式:
// 用户要能回答「这次压缩省了多少、花了多久」。
func TestCompactWritesHistoryRecord(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"<state_snapshot>## 目标\n压缩</state_snapshot>"}}]}`))
	}))
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"main-model"}, DefaultModel: "main-model", TitleModel: "main-model",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	// 卡片事件走 emitHook(测试环境没有 wails 运行时 context)
	app.emitHook = func(ev agent.StreamEvent) {}
	var history []agent.ChatMsg
	for i := 0; i < 4; i++ {
		history = append(history,
			agent.ChatMsg{Role: "user", Content: "需求" + string(rune('A'+i)) + ":" + strings.Repeat("细节要求。", 200)},
			agent.ChatMsg{Role: "assistant", Content: "回复" + string(rune('A'+i)) + ":" + strings.Repeat("说明内容。", 200)})
	}
	msgs := agent.BuildAgentMessages(history, "", 0, "")
	ctx := context.WithValue(context.Background(), agent.HostKey, agent.Host(app))
	ctx = context.WithValue(ctx, agent.RequestIdKey, "req-rec")
	ctx = context.WithValue(ctx, agent.ModelKey, "main-model")
	ctx = agent.WithCompactReason(ctx, "threshold")

	removed, _, _ := app.Compact(ctx, "rec-conv", srv.URL, "", &msgs, 0)
	if removed == 0 {
		t.Fatal("应删除被压缩的消息")
	}
	recs := app.CompactHistory("rec-conv")
	if len(recs) != 1 {
		t.Fatalf("压缩记录条数 = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Mode == "" {
		t.Error("记录缺少压缩方式")
	}
	if rec.BeforeTokens <= 0 || rec.AfterTokens <= 0 {
		t.Errorf("记录缺少前后占用: %+v", rec)
	}
	if rec.AfterTokens >= rec.BeforeTokens {
		t.Errorf("压缩后占用应下降: %d → %d", rec.BeforeTokens, rec.AfterTokens)
	}
	if rec.Segments == 0 {
		t.Error("记录缺少覆盖段数")
	}
}
