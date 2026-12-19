package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

/* 协同 agent 的运行权与信箱销账顺序(第二轮审查 P2-1 的回归用例)。
 *
 * 锁住的不变式:只有**确实要跑的那一次**才把未读来信标已读。
 * 从前 collabStart 先 unreadFor(标已读并落盘)后 beginRunGuarded(抢运行权),
 * 并发唤醒(用户连点 agent_send、上一轮收尾再唤醒、工具层 start)时输掉竞争的
 * 那一次已经把来信销账,内容却既没进 Turns 也没进模型输入 → 静默丢信。 */

// collabDiskMailRead 直接从 collab.json 读某条来信的已读位(证明「落盘」这一半)。
func collabDiskMailRead(t *testing.T, conv, msgId string) bool {
	t.Helper()
	path, err := collabStateFile(conv)
	if err != nil {
		t.Fatalf("取状态文件路径失败: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读状态文件失败: %v", err)
	}
	var st collabState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("状态文件不是合法 JSON: %v", err)
	}
	for _, m := range st.Mail {
		if m.ID == msgId {
			return m.Read
		}
	}
	t.Fatalf("状态文件里没有消息 %s", msgId)
	return false
}

// TestCollabClaimRunningKeepsInbox 已有一次运行在跑时,后来的抢占不得销账。
func TestCollabClaimRunningKeepsInbox(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	m.unreadFor(conv, ag.ID) // 派单消息当作已被首轮取走
	m.addTurn(conv, ag.ID, "user", "写三章文档")

	// 第一次抢占:拿到那条引导,并把手里的运行权置起来
	if _, err := m.send(conv, collabMain, ag.ID, collabKindGuide, "追加要求:用中文写"); err != nil {
		t.Fatalf("send: %v", err)
	}
	msgs, claim := m.claimRunWithInbox(conv, ag.ID, "开始分析")
	if claim != collabClaimOK || len(msgs) != 1 || !strings.Contains(msgs[0].Text, "追加要求") {
		t.Fatalf("第一次抢占应拿到那条引导: claim=%v msgs=%+v", claim, msgs)
	}

	// 第二轮来信(治具:模拟「赢家已经起跑,又来了新消息」)
	second, err := m.send(conv, collabMain, ag.ID, collabKindGuide, "第二条:写完再补目录")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	// 并发唤醒的输家:必须看见「已在跑」,且绝不能把第二条销账
	if _, claim := m.claimRunWithInbox(conv, ag.ID, "开始分析"); claim != collabClaimRunning {
		t.Fatalf("已在跑时应返回 collabClaimRunning,得到 %v", claim)
	}
	if !m.hasUnread(conv, ag.ID) {
		t.Fatal("输掉竞争的那次把未读来信销账了(内容不会再进模型输入)")
	}
	if collabDiskMailRead(t, conv, second.ID) {
		t.Fatal("输掉竞争的那次把来信标成了已读并落盘")
	}
}

// TestCollabClaimNoContentLeavesStateUntouched 没内容可跑时不抢运行权、不动状态。
func TestCollabClaimNoContentLeavesStateUntouched(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	m.unreadFor(conv, ag.ID) // 信箱已清空
	m.addTurn(conv, ag.ID, "user", "写三章文档")

	if msgs, claim := m.claimRunWithInbox(conv, ag.ID, "开始分析"); claim != collabClaimNoContent || len(msgs) != 0 {
		t.Fatalf("没有来信且历史已完整时应返回 collabClaimNoContent: claim=%v msgs=%d", claim, len(msgs))
	}
	v, ok := m.get(conv, ag.ID)
	if !ok {
		t.Fatal("取不到 agent 视图")
	}
	if v.Status != collabStatusIdle {
		t.Fatalf("没内容可跑不应改状态,得到 %q", v.Status)
	}
	if v.RunStartedAt != 0 {
		t.Fatalf("没内容可跑不应置运行态,runStart=%d", v.RunStartedAt)
	}
	// 无内容时也不能新建/覆盖任何东西:信箱与历史都不变
	if m.hasUnread(conv, ag.ID) {
		t.Fatal("没有可跑内容时不该有未读标记变动")
	}
	if got, _ := m.get(conv, ag.ID); len(got.Turns) != 1 {
		t.Fatalf("没内容可跑不应往历史里加轮次: %+v", got.Turns)
	}
}

// TestCollabStartConcurrentDoesNotDropInbox 并发唤醒时来信必然进入模型输入。
func TestCollabStartConcurrentDoesNotDropInbox(t *testing.T) {
	a := newCollabTestApp(t)
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		// 故意慢一点:让并发的其余 collabStart 与这一轮重叠(正是出问题的窗口)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"收到,继续写"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.DefaultModel = "mock-model"
	cfg.Models = []string{"mock-model"}
	cfg.PermissionMode = "auto"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	m := a.CollabManager()
	conv := "main-claim-race"
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	// 第二条来信:它必须随任务一起进本轮输入,不能只被标成已读
	if _, err := m.send(conv, collabMain, ag.ID, collabKindGuide, "追加要求:用中文写"); err != nil {
		t.Fatalf("send: %v", err)
	}

	// 并发唤醒(用户连点 agent_send、本轮收尾再唤醒、工具层 start 是同几路入口)
	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _ = a.collabStart(conv, ag.ID)
		}()
	}
	close(start)
	wg.Wait()

	// 等这一轮跑完
	deadline := time.Now().Add(15 * time.Second)
	var v collabAgentView
	for time.Now().Before(deadline) {
		v, _ = m.get(conv, ag.ID)
		if v.Status != collabStatusRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v.Status == collabStatusRunning {
		t.Fatal("这一轮没在 15s 内跑完")
	}

	// 只应有一个 user 轮,且内容必须包含那条引导(输了竞争的那次没销账)
	var users []string
	for _, turn := range v.Turns {
		if turn.Role == "user" {
			users = append(users, turn.Text)
		}
	}
	if len(users) != 1 {
		t.Fatalf("user 轮数量 = %d,期望 1: %+v", len(users), users)
	}
	if !strings.Contains(users[0], "追加要求:用中文写") {
		t.Fatalf("来信没有进入本轮输入(静默丢信):\n%s", users[0])
	}
	if !strings.Contains(users[0], "写三章文档") {
		t.Fatalf("派单原话也应在本轮输入里:\n%s", users[0])
	}

	// 模型侧同样得收到那条引导,且只跑了一轮
	mu.Lock()
	joined := strings.Join(bodies, "\n")
	n := len(bodies)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("模型请求次数 = %d,期望 1(并发唤醒只该起一轮)", n)
	}
	if !strings.Contains(joined, "追加要求:用中文写") {
		t.Fatalf("模型请求里没有那条引导:\n%s", joined)
	}
	if v.Rounds != 1 {
		t.Fatalf("轮次计数 = %d,期望 1", v.Rounds)
	}
}
