package agent

import "testing"

/* ================= 终态事件必须带走未消费的引导 =================
 *
 * 从前未消费的引导走单独的 guidance_lost 事件,由 defer 在 return 之后发出——
 * 顺序固定是「done|error → guidance_lost」,而前端在 done/error 里就退订了订阅。
 * 于是那段「撤气泡 + 退回排队 + 取回附件」的恢复逻辑是结构性死代码:
 * error/用户停止收尾时引导已入账却永远不会被消费,用户看到「引导气泡悬空 + 错误气泡」。
 * 现在引导搭终态事件(StreamEvent.LostGuidance)一起回去,顺序问题不存在了。
 */

// emitOnlyHost 只实现 Emit 的宿主(其余方法嵌入 nil 接口,本包用例不调用它们)
type emitOnlyHost struct {
	Host
	events []StreamEvent
}

func (h *emitOnlyHost) Emit(ev StreamEvent) { h.events = append(h.events, ev) }

func TestEmitTerminalCarriesLostGuidance(t *testing.T) {
	h := &emitOnlyHost{}
	e := NewEngine(h)
	req := StreamRequest{ConvId: "c1", RequestId: "r1"}

	// 模拟「请求在跑、用户投递了引导」:先登记运行中的请求
	e.mu.Lock()
	e.convStream[req.ConvId] = req.RequestId
	e.mu.Unlock()
	if e.InjectGuidanceFor(req.ConvId, "old", "q1", "上一轮的消息") {
		t.Fatal("拒绝其他轮次迟到的引导")
	}
	if !e.InjectGuidance(req.ConvId, "把配色改暖一点") {
		t.Fatal("运行中的对话应能投递引导")
	}

	e.emitTerminal(h, req, StreamEvent{Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId})
	if len(h.events) != 1 {
		t.Fatalf("事件数 = %d, want 1", len(h.events))
	}
	got := h.events[0].LostGuidance
	if len(got) != 1 || got[0] != "把配色改暖一点" {
		t.Fatalf("终态事件应带上未消费的引导, got %v", got)
	}

	if e.InjectGuidanceFor(req.ConvId, req.RequestId, "late", "迟到的引导") {
		t.Fatal("终态发出后不能再接收引导")
	}

	// 再次收口不能重复交回(引导已经从队列里取走)
	e.emitTerminal(h, req, StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId})
	if len(h.events) != 2 || len(h.events[1].LostGuidance) != 0 {
		t.Fatalf("引导不该被重复交回: %+v", h.events[1].LostGuidance)
	}
}

// 没有引导时终态事件不带该字段(前端不会误触发「退回排队」)
func TestEmitTerminalWithoutGuidance(t *testing.T) {
	h := &emitOnlyHost{}
	e := NewEngine(h)
	req := StreamRequest{ConvId: "c2", RequestId: "r2"}
	e.emitTerminal(h, req, StreamEvent{Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId})
	if len(h.events) != 1 || len(h.events[0].LostGuidance) != 0 {
		t.Fatalf("无引导时不该带 LostGuidance: %+v", h.events)
	}
}
