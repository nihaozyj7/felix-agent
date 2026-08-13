package agent

import (
	"context"
	"sync"
)

// Engine 是 agent 引擎:持有宿主与请求取消表,Run 执行一轮工具调用循环。
// 引擎逻辑(工具循环、权限决策、流式解析、循环检测、上下文构建)将在
// 后续步骤逐步从宿主迁移至此,使引擎可脱离宿主独立复用与测试。
type Engine struct {
	host    Host
	mu      sync.Mutex
	streams map[string]context.CancelFunc
}

// NewEngine 创建一个引擎实例。host 提供引擎所需的外部能力。
func NewEngine(host Host) *Engine {
	return &Engine{host: host, streams: map[string]context.CancelFunc{}}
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

// Run 执行一轮 agent 对话(工具调用循环)。逻辑尚未迁移,当前为占位;
// 将在后续步骤(dev/agent-loop)迁移 runAgent 主循环至此。
func (e *Engine) Run(req StreamRequest, cfg Config, baseURL, apiKey, model string) {
	// TODO(dev/agent-loop):迁移工具调用循环到引擎。
	_ = e.host
}
