package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

/* ================= 请求级状态隔离(B05 / B06) =================
 *
 * 上下文压力与「工具描述精简档位」从前是包级全局量(atomic),主对话、协同 agent、
 * 验收会话并发跑在同一个进程里时后写者会覆盖前者:别的高压 agent 能把本轮工具结果
 * 按最紧档截短、别的窗口能决定本轮用完整还是精简 schema(prompt cache 整段失配)。
 * 现在两者都改成请求级:压力走 actx(agent.ContextPressureOf),精简档位由引擎按
 * 本请求窗口判定后作为参数传给 host.ToolSchemas(disabled, model, compact)。
 */

// isoHost 记录引擎传给宿主的精简档位与工具 ctx 上的压力。
type isoHost struct {
	verificationHost
	mu           sync.Mutex
	compactFlags []bool
	onTool       func(ctx context.Context)
	curModel     string
}

func (h *isoHost) Emit(ev StreamEvent) {
	h.mu.Lock()
	h.events = append(h.events, ev)
	h.mu.Unlock()
}

// ToolSchemas:compact=false 返回一份很占窗口的大 schema(约 2 万 token),
// compact=true 返回精简后的小 schema —— 对应根包 compactToolSchemas 的截短行为。
func (h *isoHost) ToolSchemas(_ map[string]bool, _ string, compact bool) []map[string]any {
	h.mu.Lock()
	h.compactFlags = append(h.compactFlags, compact)
	h.mu.Unlock()
	if compact {
		return []map[string]any{{"type": "function", "function": map[string]any{"name": "read", "description": "读数"}}}
	}
	return bigSchema(10, 2000)
}

func (h *isoHost) FindTool(name string) (*Tool, bool) { return readTool(name), true }

func (h *isoHost) ExecuteTool(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	if h.onTool != nil {
		h.onTool(ctx)
	}
	return "ok", nil
}

func (h *isoHost) FeedResult(_ context.Context, _ string, _ string, _ json.RawMessage, result string, _ error) (string, string) {
	return result, ""
}

func (h *isoHost) CurrentModel(string) string { return h.curModel }

// takeFlags 取走并清空记录的 compact 档位序列。
func (h *isoHost) takeFlags() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]bool(nil), h.compactFlags...)
	h.compactFlags = nil
	return out
}

// flagsString 把档位序列转成 "false,true" 便于断言失败时阅读。
func flagsString(flags []bool) string {
	parts := make([]string, len(flags))
	for i, f := range flags {
		parts[i] = fmt.Sprint(f)
	}
	return strings.Join(parts, ",")
}

// loopTestServer 起一个假模型:第 1 次请求返回一次工具调用,之后返回正文收尾。
// bodies 非空时记录每次请求体,供断言「真正发给模型的是哪个档位的 schema」。
func loopTestServer(t *testing.T, bodies *[]string) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bodies != nil {
			*bodies = append(*bodies, string(body))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"好"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testLoopCfg() Config {
	return Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}
}

// TestSchemaCompactFlagPerRun 精简档位按本请求窗口判定:大窗口不精简、小窗口精简,
// 并且档位是传给宿主的参数(不走包级开关),后续请求不受前一次判定残留影响。
func TestSchemaCompactFlagPerRun(t *testing.T) {
	// 大窗口(400k):2 万 token 的 schema 远低于 12% 线 → 全程 compact=false
	hBig := &isoHost{}
	var bigBodies []string
	srvBig := loopTestServer(t, &bigBodies)
	NewEngine(hBig).Run(StreamRequest{Prompt: "q", ConvId: "c-big", RequestId: "r-big", MaxContextTokens: 400000},
		testLoopCfg(), t.TempDir(), srvBig.URL, "k", "m")
	flagsBig := hBig.takeFlags()
	for _, f := range flagsBig {
		if f {
			t.Fatalf("大窗口不该精简 schema, 档位序列=%s", flagsString(flagsBig))
		}
	}
	if len(bigBodies) == 0 || !strings.Contains(bigBodies[0], strings.Repeat("描", 100)) {
		t.Fatal("大窗口请求里应携带完整工具描述")
	}

	// 小窗口(128k):2 万 token > 12% 线 → 先按完整 schema 探测,再取精简档
	hSmall := &isoHost{}
	var smallBodies []string
	srvSmall := loopTestServer(t, &smallBodies)
	NewEngine(hSmall).Run(StreamRequest{Prompt: "q", ConvId: "c-small", RequestId: "r-small", MaxContextTokens: 128000},
		testLoopCfg(), t.TempDir(), srvSmall.URL, "k", "m")
	flags := hSmall.takeFlags()
	sawTrue := false
	for _, f := range flags {
		if f {
			sawTrue = true
		}
	}
	if !sawTrue || flags[len(flags)-1] != true {
		t.Fatalf("小窗口应改用精简档 schema, 档位序列=%s", flagsString(flags))
	}
	if len(smallBodies) == 0 || strings.Contains(smallBodies[0], strings.Repeat("描", 100)) {
		t.Fatal("小窗口请求里不应再携带完整工具描述")
	}
}

// TestModelSwitchRecomputesSchemaCompact 运行中切模型后,精简档位要按新模型窗口重算:
// 旧模型大窗口→未精简;新模型窗口小到 schema 超线,就必须重新取精简 schema。
func TestModelSwitchRecomputesSchemaCompact(t *testing.T) {
	h := &isoHost{curModel: "writer"} // 未收录模型 → 默认 131072 窗口
	var bodies []string
	srv := loopTestServer(t, &bodies)
	NewEngine(h).Run(StreamRequest{Prompt: "q", ConvId: "c-switch", RequestId: "r-switch", MaxContextTokens: 400000},
		testLoopCfg(), t.TempDir(), srv.URL, "k", "m")
	flags := h.takeFlags()
	// 预期:初始探测 false → 切模型后重新探测 false → 取精简档 true
	sawTrue, last := false, false
	for _, f := range flags {
		if f {
			sawTrue = true
		}
		last = f
	}
	if !sawTrue || !last {
		t.Fatalf("切到小窗口模型后应重新判定并改用精简 schema, 档位序列=%s", flagsString(flags))
	}
	for i, body := range bodies {
		if strings.Contains(body, strings.Repeat("描", 100)) {
			t.Fatalf("第 %d 次模型请求仍携带完整工具描述:切模型后的精简档位没生效", i+1)
		}
	}
	// 确认切模型事件已发出(用例前提:真的切了)
	switched := false
	for _, ev := range h.events {
		if ev.Kind == "model_switched" {
			switched = true
		}
	}
	if !switched {
		t.Fatal("用例应真的触发模型切换")
	}
}

// TestContextPressureIsPerRun 并发的两次运行各自携带自己的上下文压力:
// A 上下文接近预算, B 几乎是空的。A 的工具执行在 B 也进入工具后(旧实现在此刻
// 的包级全局量早已被 B 的 0 压力覆盖)再读自己 ctx 上的压力,仍应是 A 的高压。
func TestContextPressureIsPerRun(t *testing.T) {
	srvA := loopTestServer(t, nil)
	srvB := loopTestServer(t, nil)

	var aPressure, bPressure float64
	aInTool, bInTool := make(chan struct{}), make(chan struct{})
	releaseB := make(chan struct{})
	var onceA, onceB sync.Once

	hA := &isoHost{onTool: func(ctx context.Context) {
		onceA.Do(func() {
			close(aInTool)
			<-bInTool // 等 B 也进入工具(旧实现里全局压力此时已被 B 覆盖)
			aPressure = ContextPressureOf(ctx)
			close(releaseB)
		})
	}}
	hB := &isoHost{onTool: func(ctx context.Context) {
		onceB.Do(func() {
			close(bInTool)
			<-releaseB
			bPressure = ContextPressureOf(ctx)
		})
	}}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		NewEngine(hA).Run(StreamRequest{Prompt: strings.Repeat("压", 60000), ConvId: "c-a", RequestId: "r-a", MaxContextTokens: 128000},
			testLoopCfg(), t.TempDir(), srvA.URL, "k", "m")
	}()
	go func() {
		defer wg.Done()
		NewEngine(hB).Run(StreamRequest{Prompt: "hi", ConvId: "c-b", RequestId: "r-b", MaxContextTokens: 128000},
			testLoopCfg(), t.TempDir(), srvB.URL, "k", "m")
	}()
	wg.Wait()

	if aPressure < 0.3 {
		t.Fatalf("A 的上下文压力应明显高于 0, got %v", aPressure)
	}
	if bPressure > 0.05 {
		t.Fatalf("B 的上下文压力应接近 0, got %v", bPressure)
	}
	if aPressure <= bPressure {
		t.Fatalf("两次运行的压力应各自独立: A=%v B=%v", aPressure, bPressure)
	}
}

// TestContextPressureReachesFeedResult 压力必须经工具 ctx 传进 FeedResult:
// 宿主回填工具结果时读的是本次工具执行 ctx 上的压力(根包 dynamicPreviewChars 同理)。
func TestContextPressureReachesFeedResult(t *testing.T) {
	var execP, feedP float64
	h := &isoHost{onTool: func(ctx context.Context) { execP = ContextPressureOf(ctx) }}
	// 包一层 RAM:用独立的包装宿主把 FeedResult 里的 ctx 压力记下来
	wrapped := &feedPressureHost{isoHost: h, pressure: &feedP}
	srv := loopTestServer(t, nil)
	NewEngine(wrapped).Run(StreamRequest{Prompt: strings.Repeat("压", 40000), ConvId: "c-f", RequestId: "r-f", MaxContextTokens: 128000},
		testLoopCfg(), t.TempDir(), srv.URL, "k", "m")
	if execP <= 0 || feedP <= 0 {
		t.Fatalf("工具执行与结果回填都应看到同一轮压力: exec=%v feed=%v", execP, feedP)
	}
	if execP != feedP {
		t.Fatalf("ExecuteTool 与 FeedResult 看到的压力应一致: exec=%v feed=%v", execP, feedP)
	}
}

// feedPressureHost 记录 FeedResult 时 ctx 上的压力。
type feedPressureHost struct {
	*isoHost
	pressure *float64
}

func (h *feedPressureHost) FeedResult(ctx context.Context, convId, toolName string, args json.RawMessage, result string, err error) (string, string) {
	*h.pressure = ContextPressureOf(ctx)
	return result, ""
}
