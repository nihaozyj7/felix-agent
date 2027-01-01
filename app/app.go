package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mark3labs/mcp-go/server"

	"felix/agent"
	"felix/builtinmcp"
	"felix/drawmcp"
	"felix/webdoc"
)

type App struct {
	ctx context.Context
	// MCP 服务器管理
	mcp *mcpManager
	// agent 引擎(工具调用循环)
	engine *agent.Engine
	// 工具调用确认(ask 模式):callId -> 等待中的确认
	toolAskMu  sync.Mutex
	toolAskMap map[string]*toolAskEntry
	// 表单提问(ask_user):callId -> 等待中的表单
	formMu  sync.Mutex
	formMap map[string]*formEntry
	// 循环检测确认:requestId -> 等待中的确认(用户决定继续/结束)
	loopAskMu  sync.Mutex
	loopAskMap map[string]chan bool
	// 后台任务注册表(命令工具 background:true 启动):task id -> 任务
	bgMu    sync.Mutex
	bgTasks map[string]*bgTask
	// 手动压缩运行表(上下文面板按钮):convId -> 运行中的压缩(用于进度/取消)
	compactMu   sync.Mutex
	compactRuns map[string]*compactSession
	// 协同 agent(多对话互联)的状态与信箱,见 collab.go
	collabOnce sync.Once
	collab     *collabManager
	// 协同进度事件的发射钩子(测试注入;为空走 Wails runtime)
	collabEmitHook func(CollabEvent)
	// 手动压缩进度事件的发射钩子(测试注入;为空走 Wails runtime)
	compactEmitHook func(CompactProgressEvent)
	// 共享 LLM HTTP 客户端(连接池复用,懒创建)
	llmOnce   sync.Once
	llmClient *http.Client
	// 流事件全局序号(每个事件唯一递增,前端按序重建消息模型)
	seqMu     sync.Mutex
	streamSeq uint64
	// 事件发射钩子(测试注入;为空走 Wails runtime)
	emitHook func(StreamEvent)
	// 对话当前模型(运行中切换:前端下拉切换后写入,引擎每轮读取,见 stream_model.go)
	convPermissions sync.Map // 对话 ID → 当前权限，主对话与协同共用
	convModelMu     sync.Mutex
	convModel       map[string]string
	// 对话当前思考强度(仅内存:协同 agent「跟随主对话思考强度」时读它,见 stream_model.go)
	convThinkingMu sync.Mutex
	convThinking   map[string]string
	// 用户已确认「仍然关闭」(关闭保护放行标记,见 closeguard.go)
	quitConfirmed atomic.Bool
	// ACP 无窗口模式的人机交互接管点(见 acp_bridge.go);nil = 正常 GUI 行为
	acpHooks acpInteractions
}

func NewApp() *App {
	a := &App{
		mcp:         newMCPManager(),
		toolAskMap:  map[string]*toolAskEntry{},
		loopAskMap:  map[string]chan bool{},
		formMap:     map[string]*formEntry{},
		bgTasks:     map[string]*bgTask{},
		compactRuns: map[string]*compactSession{},
		collab:      newCollabManager(),
	}
	a.engine = agent.NewEngine(a)
	a.mcp.draw = func() *server.MCPServer {
		return drawmcp.NewServer(func() drawmcp.Config {
			cfg := a.loadSettings()
			return drawmcp.Config{DrawBaseURL: cfg.DrawBaseURL, DrawAPIKey: cfg.DrawAPIKey, DrawOutDir: drawOutDir}
		})
	}
	a.mcp.builtin = a.builtinMCPServer
	return a
}

// builtinMCPServer 构造内置 MCP server(名称未知时返回 false)。
// 传入的 ConfigFunc 在每次工具调用时读取设置,因此改密钥/地址无需重连。
func (a *App) builtinMCPServer(name string) (*server.MCPServer, bool) {
	return builtinmcp.Build(name, func() builtinmcp.Config {
		cfg := a.loadSettings()
		return builtinmcp.Config{
			BaseURL: cfg.SearchBaseURL, APIKey: cfg.SearchAPIKey,
		}
	})
}

// drawOutDir 绘图结果落盘目录:当前对话工作区的 drawings/(工具调用的 ctx 里带着工作区)。
// 未登记工作区 / 无工作区时返回空串,绘图工具会直接报错。
func drawOutDir(ctx context.Context) string {
	ws := agent.Workspace(ctx)
	if strings.TrimSpace(ws) == "" {
		return ""
	}
	return filepath.Join(ws, drawOutDirName)
}

// drawOutDirName 绘图结果在工作区里的子目录名(工具说明里写的就是它)
const drawOutDirName = "drawings"

// llmHTTPClient 返回共享的 LLM 流式 HTTP 客户端(复用连接池,懒创建)。
// 不设总时长超时:SSE 流式下模型可长时间思考/输出,总时长超时会在思考较久
// 时强制断开连接(网关侧表现为"客户端断开连接");仅对连接与响应头阶段设
// 超时(服务端迟迟不开始响应视为异常),响应开始后由 streamLLMWithTools 内
// 的流空闲超时兜底。
func (a *App) llmHTTPClient() *http.Client {
	a.llmOnce.Do(func() {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DialContext = (&net.Dialer{Timeout: 60 * time.Second}).DialContext
		t.TLSHandshakeTimeout = 120 * time.Second
		t.ResponseHeaderTimeout = 120 * time.Second
		a.llmClient = &http.Client{Transport: t}
	})
	return a.llmClient
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.engine.SetBaseContext(ctx)
	// 落地内置技能(仅首次创建,不覆盖用户编辑);纯磁盘写,放后台执行避免拖慢窗口首帧
	// (失败只记日志,不阻断启动;用户此时若正好打开技能列表,下一次刷新即可看到)
	safeGo("启动落地内置技能", ensureBuiltinSkills)
	a.initCtxLog()
	a.initPerfLog()
	webdoc.SweepLeftoversAsync()
	// 图片临时文件(temp\<对话id>\ 与 temp\pasted\)从不过期会无限增长,启动时清旧的
	SweepTempImagesAsync()
	go func() {
		// 启动时后台连接 MCP server(不阻塞界面)
		// recover 兜底:任何未预料的 panic 都不能让整个应用崩溃
		defer func() {
			if r := recover(); r != nil {
				log.Printf("startup 后台 MCP 连接 panic: %v", r)
			}
		}()
		a.startMCPOnStartup()
		// 启动后台保活:每 60s 心跳探测,断线自动重连(不再依赖手动刷新)
		a.mcp.startAutoReconnect(a)
	}()
	selftestInject(a.ctx) // 端到端自检注入(不设 FELIX_SELFTEST_JS 时为空操作,见 selftest.go)
}

// startMCPOnStartup 启动时连接 MCP server。
// 不能只按「用户启用了几个 server」决定是否调用:内置 DeepSeek 搜索不登记在
// settings.json 的 mcpServers 里(见 mergeConfiguredServers),默认配置下用户 server
// 数就是 0,只看数量会让内置搜索永不连接,工具 schema 里也看不到它。
// RefreshMCP 内部已按 mergeConfiguredServers 取并集,且幂等;全禁用时不会发起任何
// 连接(只是空转),某个 server 连不上也只会留下一条 error 状态,故无条件调用。
func (a *App) startMCPOnStartup() {
	a.RefreshMCP()
}

/* ================= 大模型对话 ================= */

// ChatMsg 对话消息(定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容)
type ChatMsg = agent.ChatMsg

// resolveModel 解析请求的模型:设置列表中的真实模型 ID 直接使用;
// 未指定时用默认模型,再回退模型列表第一个;都为空时返回空串(由前端保证配置)。
func resolveModel(requested string, cfg Settings) string {
	switch strings.TrimSpace(requested) {
	case "":
		if cfg.DefaultModel != "" {
			return cfg.DefaultModel
		}
		if len(cfg.Models) > 0 {
			return cfg.Models[0] // 未设默认模型时取模型列表第一个
		}
		return ""
	default:
		return strings.TrimSpace(requested)
	}
}

// callLLM 非流式 LLM 调用(标题生成/摘要压缩);复用共享连接池客户端
func callLLM(baseURL, apiKey, model, prompt string, history []ChatMsg, thinking string) (string, error) {
	var extra map[string]any
	if thinking != "" {
		extra = thinkingParamFor(model, thinking)
	}
	return callLLMWithParams(context.Background(), sharedLLMClient120(), baseURL, apiKey, model, prompt, history, extra)
}

// sharedLLMClient120 非流式 LLM 调用共享客户端(120s 超时;包级单例,复用连接池,
// 避免每次调用都新建连接 + TLS 握手)
var (
	llm120Once   sync.Once
	llm120Client *http.Client
)

func sharedLLMClient120() *http.Client {
	llm120Once.Do(func() {
		llm120Client = &http.Client{Timeout: 120 * time.Second}
	})
	return llm120Client
}

// callLLMWithParams 同 callLLMWithCtx,并可注入额外请求体参数(如关闭思考模式);
// extra 不覆盖基础字段(model / messages / stream)。
func callLLMWithParams(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt string, history []ChatMsg, extra map[string]any) (string, error) {
	messages := make([]ChatMsg, 0, len(history)+1)
	for _, m := range history {
		if m.Role != "user" && m.Role != "assistant" && m.Role != "system" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		messages = append(messages, m)
	}
	messages = append(messages, ChatMsg{Role: "user", Content: prompt})

	body := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   false,
	}
	for k, v := range extra {
		if _, exists := body[k]; !exists {
			body[k] = v
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("llm http %d: %s", resp.StatusCode, truncate(string(data), 300))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("llm 返回空 choices")
	}
	return parsed.Choices[0].Message.Content, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
