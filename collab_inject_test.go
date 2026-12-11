package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

/* 协同 agent(R5):信箱的即时送达(运行中经引导注入)与离线前置(下次发送时带上)。 */

func TestCollabInjectOnDelivery(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	var injected []string
	m.injectHook = func(convId, text string) bool {
		injected = append(injected, convId+"|"+text)
		return true
	}
	conv := "main-inject"
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.unreadFor(conv, ag.ID) // 清掉派单消息

	// 主对话正在跑 → 上报即时送达并销账
	if _, err := m.send(conv, ag.ID, collabMain, collabKindReport, "三章写完了"); err != nil {
		t.Fatal(err)
	}
	if len(injected) != 1 || !strings.HasPrefix(injected[0], conv+"|") || !strings.Contains(injected[0], "三章写完了") {
		t.Fatalf("应即时注入主对话: %v", injected)
	}
	if m.hasUnread(conv, collabMain) {
		t.Fatal("送达成功后不应再留未读")
	}

	// 收件方没在跑(注入失败) → 留在信箱等下次运行
	injected = nil
	m.injectHook = func(convId, text string) bool { return false }
	if _, err := m.send(conv, ag.ID, collabMain, collabKindReport, "第二条"); err != nil {
		t.Fatal(err)
	}
	if !m.hasUnread(conv, collabMain) {
		t.Fatal("未送达的消息应留作未读")
	}
}

func TestTakeCollabInbox(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-take"
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.injectHook = nil // 模拟「主对话没在跑」
	if _, err := m.send(conv, ag.ID, collabMain, collabKindReport, "第一章好了"); err != nil {
		t.Fatal(err)
	}
	pre := a.takeCollabInbox(conv)
	if !strings.Contains(pre, "协同来信") || !strings.Contains(pre, "第一章好了") || !strings.Contains(pre, "写手") {
		t.Fatalf("前置文本异常: %s", pre)
	}
	// 取走即销账
	if again := a.takeCollabInbox(conv); again != "" {
		t.Fatalf("来信取走后不应重复前置: %s", again)
	}
	// 协同 agent 自己的 convId 不做前置(它由 collabStart 管)
	if got := a.takeCollabInbox(ag.ID); got != "" {
		t.Fatalf("协同 agent 不应走主对话前置: %s", got)
	}
}

// 主对话下次发送时,离线来信必须出现在发给模型的第一条 user 消息里。
func TestStartStreamPrependsCollabInbox(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	var firstBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		data, _ := io.ReadAll(r.Body)
		firstBody = string(data)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"收到","reasoning_content":""}}]}`+"\n\n")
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

	conv := "main-stream"
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.injectHook = nil
	if _, err := m.send(conv, ag.ID, collabMain, collabKindReport, "第一章写好了"); err != nil {
		t.Fatal(err)
	}

	a.StartStream(StreamRequest{Prompt: "继续下一步", ConvId: conv, RequestId: "req-main", Model: "mock-model"})
	if firstBody == "" {
		t.Fatal("没有发出请求")
	}
	if !strings.Contains(firstBody, "协同来信") || !strings.Contains(firstBody, "第一章写好了") {
		t.Fatalf("请求体应含离线来信:\n%s", firstBody)
	}
	if !strings.Contains(firstBody, "继续下一步") {
		t.Fatalf("用户原话丢了:\n%s", firstBody)
	}
	// 主对话历史快照要更新(协同 agent 读「主对话最近 N 条」靠它)
	lines, err := m.transcript(conv, collabMain, 5)
	if err != nil || len(lines) == 0 {
		t.Fatalf("主对话快照未更新: %v %v", lines, err)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "第一章写好了") {
		t.Fatalf("快照应包含前置的来信:\n%v", lines)
	}
}
