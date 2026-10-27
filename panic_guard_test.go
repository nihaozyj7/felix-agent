package main

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestSafeGoRecoversPanic(t *testing.T) {
	var ran int32
	done := make(chan struct{})
	safeGo("测试作用域", func() {
		// 每个 defer 都会执行;真正的兜底来自 safeGo 内部的 recover。
		// 若 safeGo 没兜住 panic,本测试进程会直接终止 → 测试失败。
		defer func() {
			atomic.AddInt32(&ran, 1)
			close(done)
		}()
		panic("故意 panic")
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine 未执行")
	}
	if got := atomic.LoadInt32(&ran); got != 1 {
		t.Fatalf("defer 执行次数 = %d, 期望 1", got)
	}
}

func TestSafeGoRunsNormally(t *testing.T) {
	done := make(chan struct{})
	safeGo("正常路径", func() { close(done) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine 未执行")
	}
}

func TestStopAutoReconnectIdempotent(t *testing.T) {
	m := newMCPManager()
	stop := make(chan struct{})
	m.autoStop = stop

	// 退出流程可能多次触发 OnBeforeClose,重复停止不得 panic(重复 close 会 panic)
	m.stopAutoReconnect()
	m.stopAutoReconnect()
	m.stopAutoReconnect()

	select {
	case <-stop:
	default:
		t.Fatal("autoStop 通道未被关闭")
	}
	if m.autoStop != nil {
		t.Fatal("autoStop 关闭后应置 nil")
	}
}

func TestStartAutoReconnectIdempotent(t *testing.T) {
	m := newMCPManager()
	// 未配置 server 时循环只等 ticker,不产生副作用
	a := &App{mcp: m}
	m.startAutoReconnect(a)
	stop := m.autoStop
	m.startAutoReconnect(a)
	if m.autoStop != stop {
		t.Fatal("重复启动不应替换 autoStop 通道")
	}
	m.stopAutoReconnect()
}
