package agent

import (
	"context"
	"sync"
)

// Engine 是 agent 引擎:持有宿主与请求取消表,Run 执行一轮工具调用循环。
type Engine struct {
	host Host
	// baseCtx 应用生命周期上下文(Wails startup 注入,应用退出时取消全部流)。
	baseCtx context.Context
	mu      sync.Mutex
	streams map[string]context.CancelFunc
	// 引导注入(见 guidance.go):用户在某轮回复进行中发的「引导」不打断本轮,
	// 而是在模型下一次请求前作为 user 消息追加进消息序列。
	// convStream 记录每个对话当前在跑的 requestId(注入按对话寻址,前端只知道对话);
	// guidance 按 requestId 暂存待注入的引导文本。
	convStream map[string]string
	guidance   map[string][]string
}

// NewEngine 创建一个引擎实例。host 提供引擎所需的外部能力。
func NewEngine(host Host) *Engine {
	return &Engine{
		host:       host,
		streams:    map[string]context.CancelFunc{},
		convStream: map[string]string{},
		guidance:   map[string][]string{},
	}
}

// SetBaseContext 设置应用生命周期上下文(应用退出时取消所有在跑的流)。
func (e *Engine) SetBaseContext(ctx context.Context) {
	e.mu.Lock()
	e.baseCtx = ctx
	e.mu.Unlock()
}

// Stop 取消指定请求的流式生成(前端停止按钮调用)。
func (e *Engine) Stop(requestId string) {
	e.mu.Lock()
	cancel, ok := e.streams[requestId]
	e.mu.Unlock()
	if ok {
		cancel()
	}
}

// RunningCount 返回当前仍在运行的流数(关闭前「有任务进行中」的判定用)。
func (e *Engine) RunningCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.streams)
}

// Active 返回指定请求的流是否仍在运行(测试/观测用)。
func (e *Engine) Active(requestId string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.streams[requestId]
	return ok
}
