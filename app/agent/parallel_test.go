package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// prefetchHost 只实现预取用到的方法,其余方法走内嵌接口的零值
// (预取路径不会调用它们)。
type prefetchHost struct {
	Host
	outside string
	tools   map[string]*Tool
	exec    func(ctx context.Context, name string, args json.RawMessage) (string, error)
}

func (h *prefetchHost) OutsideWriteTarget(string, json.RawMessage, string) string { return h.outside }

func TestNoPrefetchOutside(t *testing.T) {
	h := &prefetchHost{outside: "outside", tools: map[string]*Tool{"read": readTool("read")}}
	for _, mode := range []string{"auto", "ask"} {
		if len(prefetchReadOnly(h, context.Background(), "c", "r", 0, makeCalls("read", "read"), Config{PermissionMode: mode}, nil, 0)) != 0 {
			t.Fatal("越界读取不得预取")
		}
	}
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
	// 取结果(模拟主循环按序消费;结果通道按调用下标索引)
	for i, tc := range calls {
		pr := <-got[i]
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
	if _, ok := got[0]; !ok {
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

// TestPrefetchKeyedByIndex 模型给的 id 重复/为空时,预取结果仍按调用在本轮里的
// 位置一一对应:按 id 索引会让两个调用共用一个通道,结果互换/覆盖。
func TestPrefetchKeyedByIndex(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read")},
		exec: func(ctx context.Context, name string, args json.RawMessage) (string, error) {
			// 用参数区分调用:结果必须与发起它的那个调用一致
			return "result:" + string(args), nil
		},
	}
	args := []string{`{"path":"a"}`, `{"path":"b"}`, `{"path":"c"}`}
	ids := []string{"dup", "dup", ""}
	calls := make([]ToolCall, len(args))
	for i := range args {
		calls[i] = mkCall("read", args[i])
		calls[i].ID = ids[i]
	}
	got := prefetchReadOnly(h, context.Background(), "c1", "r1", 3, calls, Config{PermissionMode: "auto"}, nil, 0)
	if len(got) != 3 {
		t.Fatalf("3 个调用都应按位置预取(不因 id 重复而丢), got %d", len(got))
	}
	for i := range calls {
		ch, ok := got[i]
		if !ok {
			t.Fatalf("下标 %d 缺少预取通道(键为 %v)", i, keysOf(got))
		}
		pr := <-ch
		if pr.err != nil || pr.result != "result:"+args[i] {
			t.Fatalf("下标 %d 拿到别人的结果: %q %v (want result:%s)", i, pr.result, pr.err, args[i])
		}
	}
}

// TestPrefetchOffsetKey 从轮次中间开始的预取用「本轮绝对下标」(offset+i)作键,
// 与主循环的 idx 对齐。
func TestPrefetchOffsetKey(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read")},
		exec:  func(ctx context.Context, name string, args json.RawMessage) (string, error) { return "ok", nil },
	}
	got := prefetchReadOnly(h, context.Background(), "c1", "r1", 2, makeCalls("read", "read"), Config{PermissionMode: "auto"}, nil, 3)
	if len(got) != 2 {
		t.Fatalf("应预取 2 个, got %d", len(got))
	}
	for _, idx := range []int{3, 4} {
		if _, ok := got[idx]; !ok {
			t.Fatalf("键应为本轮绝对下标 %d, got %v", idx, keysOf(got))
		}
		<-got[idx]
	}
}

// TestPrefetchPanicIsolated 预取 goroutine 里的 panic 不能掀翻进程,
// 也不能让结果通道永远空着(主循环会阻塞在 <-ch):panic 转成该调用的工具错误,
// 同轮其他预取结果照常返回。
func TestPrefetchPanicIsolated(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read"), "grep": readTool("grep")},
		exec: func(ctx context.Context, name string, args json.RawMessage) (string, error) {
			if name == "grep" {
				panic("boom")
			}
			return "ok", nil
		},
	}
	got := prefetchReadOnly(h, context.Background(), "c1", "r1", 0, makeCalls("read", "grep"), Config{PermissionMode: "auto"}, nil, 0)
	if len(got) != 2 {
		t.Fatalf("应预取 2 个, got %d", len(got))
	}
	if pr := <-got[0]; pr.err != nil || pr.result != "ok" {
		t.Fatalf("同轮正常调用受影响: %+v", pr)
	}
	select {
	case pr := <-got[1]:
		if pr.err == nil || !strings.Contains(pr.err.Error(), "崩溃") {
			t.Fatalf("panic 应转成该调用的工具错误, got %+v", pr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("panic 后通道没有结果:主循环会永远阻塞")
	}
}

// TestPrefetchRecordsRealExecMs pr.ms 记的必须是工具自身执行耗时(主循环据此回填
// tool_call.execMs);不是主循环读 channel 的残余等待,也不能恒为 0。
func TestPrefetchRecordsRealExecMs(t *testing.T) {
	const per = 60 * time.Millisecond
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read"), "ls": readTool("ls")},
		exec: func(ctx context.Context, name string, args json.RawMessage) (string, error) {
			time.Sleep(per)
			return "ok", nil
		},
	}
	got := prefetchReadOnly(h, context.Background(), "c1", "r1", 0, makeCalls("read", "ls"), Config{PermissionMode: "auto"}, nil, 0)
	for i := 0; i < 2; i++ {
		pr := <-got[i]
		if pr.err != nil || pr.ms < per.Milliseconds()-10 {
			t.Fatalf("下标 %d 的 pr.ms = %d, 应接近实测耗时 %v", i, pr.ms, per)
		}
	}
}

func keysOf(m map[int]chan prefetchResult) []int {
	ks := make([]int, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}
