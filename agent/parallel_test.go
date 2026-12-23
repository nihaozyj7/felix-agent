package agent

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// prefetchHost 只实现预取用到的两个方法,其余方法走内嵌接口的零值
// (预取路径不会调用它们)。
type prefetchHost struct {
	Host
	tools map[string]*Tool
	exec  func(ctx context.Context, name string, args json.RawMessage) (string, error)
}

func (h *prefetchHost) FindTool(name string) (*Tool, bool) {
	t, ok := h.tools[name]
	return t, ok
}

func (h *prefetchHost) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	return h.exec(ctx, name, args)
}

func readTool(name string) *Tool {
	return &Tool{Name: name, ReadOnly: true}
}

func makeCalls(names ...string) []ToolCall {
	calls := make([]ToolCall, 0, len(names))
	for i, n := range names {
		var tc ToolCall
		tc.ID = string(rune('a' + i))
		tc.Function.Name = n
		tc.Function.Arguments = `{}`
		calls = append(calls, tc)
	}
	return calls
}

// TestPrefetchReadOnlyConcurrent 多个只读调用必须并发执行:总耗时接近单次,
// 而不是次数 × 单次(串行)。
func TestPrefetchReadOnlyConcurrent(t *testing.T) {
	const per = 120 * time.Millisecond
	var running, peak int32
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read"), "grep": readTool("grep"), "ls": readTool("ls")},
		exec: func(ctx context.Context, name string, args json.RawMessage) (string, error) {
			cur := atomic.AddInt32(&running, 1)
			for {
				old := atomic.LoadInt32(&peak)
				if cur <= old || atomic.CompareAndSwapInt32(&peak, old, cur) {
					break
				}
			}
			time.Sleep(per)
			atomic.AddInt32(&running, -1)
			return name + "-ok", nil
		},
	}
	e := NewEngine(h)
	calls := makeCalls("read", "grep", "ls")
	start := time.Now()
	got := prefetchReadOnly(e.host, context.Background(), "c1", "r1", 0, calls, Config{PermissionMode: "auto"}, nil, 0)
	elapsed := time.Since(start)

	if len(got) != 3 {
		t.Fatalf("3 个只读调用都应预取, got %d", len(got))
	}
	// 取结果(模拟主循环按序消费)
	for _, tc := range calls {
		pr := <-got[tc.ID]
		if pr.err != nil || pr.result != tc.Function.Name+"-ok" {
			t.Fatalf("%s 预取结果异常: %q %v", tc.Function.Name, pr.result, pr.err)
		}
	}
	if peak < 2 {
		t.Fatalf("并发峰值应为 3, got %d(说明仍在串行执行)", peak)
	}
	if elapsed > 2*per {
		t.Fatalf("并发执行耗时 %v 应接近单次 %v(串行会是 %v)", elapsed, per, 3*per)
	}
}

// TestPrefetchSkipsNonReadOnly 写工具与未注册工具不预取(必须回主循环走权限流程)。
func TestPrefetchSkipsNonReadOnly(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{
			"read":  readTool("read"),
			"write": {Name: "write"},
		},
		exec: func(ctx context.Context, name string, args json.RawMessage) (string, error) { return "", nil },
	}
	e := NewEngine(h)
	// write 在 auto 模式下也是 allowed,但它不是 parallelSafeTools 成员
	got := prefetchReadOnly(e.host, context.Background(), "c1", "r1", 0, makeCalls("read", "write", "unknown"), Config{PermissionMode: "auto"}, nil, 0)
	if len(got) != 1 {
		t.Fatalf("只有 read 应被预取, got %d", len(got))
	}
	if _, ok := got["a"]; !ok {
		t.Fatalf("read(第一个调用)应被预取")
	}
}

// TestPrefetchSkippedWhenSingle 单调用不预取(并发没有收益,保持原路径)。
func TestPrefetchSkippedWhenSingle(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read")},
		exec:  func(ctx context.Context, name string, args json.RawMessage) (string, error) { return "", nil },
	}
	e := NewEngine(h)
	if got := prefetchReadOnly(e.host, context.Background(), "c1", "r1", 0, makeCalls("read"), Config{PermissionMode: "auto"}, nil, 0); got != nil {
		t.Fatalf("单调用不应预取, got %v", got)
	}
}

// TestPrefetchSkipsDisabled 被禁用的工具不预取。
func TestPrefetchSkipsDisabled(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read"), "ls": readTool("ls")},
		exec:  func(ctx context.Context, name string, args json.RawMessage) (string, error) { return "", nil },
	}
	e := NewEngine(h)
	got := prefetchReadOnly(e.host, context.Background(), "c1", "r1", 0, makeCalls("read", "ls"), Config{PermissionMode: "auto"}, map[string]bool{"ls": true}, 0)
	if len(got) != 1 {
		t.Fatalf("禁用的 ls 不应预取, got %d", len(got))
	}
}
