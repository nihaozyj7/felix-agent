package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 验证流空闲超时:服务端发两行后停顿,超过空闲窗口客户端主动断开并报超时。
// 关键语义:超时从最后一次收到数据开始计算,而非请求总时长。
func TestStreamIdleTimeout(t *testing.T) {
	old := agentStreamIdleTime
	agentStreamIdleTime = 400 * time.Millisecond
	defer func() { agentStreamIdleTime = old }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"第一行\"}}]}\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(time.Second) // 停顿远超空闲窗口(400ms):应触发客户端空闲超时
	}))
	defer srv.Close()

	_, err := (&App{}).streamLLMWithTools(context.Background(), srv.URL, "k", "m", "", nil, nil, thinkingOff, 0.7, 1, 0,
		func(string, string) {}, func(string) {}, func(string, string) {}, func(int, string) {})
	if err == nil || !strings.Contains(err.Error(), "空闲超时") {
		t.Fatalf("want idle timeout error, got %v", err)
	}
}

// 验证持续有数据的流不受总时长限制:数据间隔 < 空闲窗口,总时长超过窗口数倍
// 仍正常完成(证明超时按最后一次数据重新计算,长思考/长输出不会被误断)。
func TestStreamKeptAliveByData(t *testing.T) {
	old := agentStreamIdleTime
	agentStreamIdleTime = 300 * time.Millisecond
	defer func() { agentStreamIdleTime = old }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for i := 0; i < 12; i++ { // 12 行,每 150ms 一行,总时长 1.8s ≈ 6 倍空闲窗口
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			fl.Flush()
			time.Sleep(150 * time.Millisecond)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var got strings.Builder
	_, err := (&App{}).streamLLMWithTools(context.Background(), srv.URL, "k", "m", "", nil, nil, thinkingHigh, 0.7, 1, 0,
		func(string, string) {}, func(string) {}, func(_ string, d string) { got.WriteString(d) }, func(int, string) {})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Len() != 12 {
		t.Fatalf("content len = %d, want 12", got.Len())
	}
}
