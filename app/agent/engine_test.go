package agent

import (
	"context"
	"testing"
)

/* ================= 引擎运行表测试(engine.go) ================= */

// RunningCount 反映仍在运行的流数量(关闭保护据此判定「有任务进行中」)
func TestEngineRunningCount(t *testing.T) {
	e := NewEngine(nil)
	if n := e.RunningCount(); n != 0 {
		t.Fatalf("新引擎应无运行中的流,得到 %d", n)
	}

	_, cancel := context.WithCancel(context.Background())
	e.mu.Lock()
	e.streams["req-1"] = cancel
	e.mu.Unlock()
	if n := e.RunningCount(); n != 1 {
		t.Fatalf("应统计到 1 个运行中的流,得到 %d", n)
	}

	// Stop 只取消不摘表(摘表由 Run 结束时负责),这里手动模拟结束
	e.mu.Lock()
	delete(e.streams, "req-1")
	e.mu.Unlock()
	if n := e.RunningCount(); n != 0 {
		t.Fatalf("流结束后应为 0,得到 %d", n)
	}
	cancel()
}
