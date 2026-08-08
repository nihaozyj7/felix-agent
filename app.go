package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type App struct {
	ctx context.Context
	mu  sync.Mutex
	// 流式请求取消表:requestId -> cancel
	streams map[string]context.CancelFunc
	// MCP 服务器管理
	mcp *mcpManager
	// 工具调用确认(ask 模式):callId -> 等待中的确认
	toolAskMu  sync.Mutex
	toolAskMap map[string]*toolAskEntry
	// 循环检测确认:requestId -> 等待中的确认(用户决定继续/结束)
	loopAskMu  sync.Mutex
	loopAskMap map[string]chan bool
	// 后台任务注册表(run_command background:true 启动):task id -> 任务
	bgMu     sync.Mutex
	bgTasks  map[string]*bgTask
	// 共享 LLM HTTP 客户端(连接池复用,懒创建)
	llmOnce   sync.Once
	llmClient *http.Client
	// 事件发射钩子(测试注入;为空走 Wails runtime)
	emitHook func(StreamEvent)
}

func NewApp() *App {
	return &App{
		streams:    map[string]context.CancelFunc{},
		mcp:        newMCPManager(),
		toolAskMap: map[string]*toolAskEntry{},
		loopAskMap: map[string]chan bool{},
		bgTasks:    map[string]*bgTask{},
	}
}

// llmHTTPClient 返回共享的 LLM HTTP 客户端(复用连接池,懒创建)
func (a *App) llmHTTPClient() *http.Client {
	a.llmOnce.Do(func() {
		a.llmClient = &http.Client{Timeout: agentToolTime}
	})
	return a.llmClient
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	go func() {
		// 启动时后台连接已启用的 MCP server(不阻塞界面)
		// recover 兜底:任何未预料的 panic 都不能让整个应用崩溃
		defer func() {
			if r := recover(); r != nil {
				log.Printf("startup 后台 MCP 连接 panic: %v", r)
			}
		}()
		cfg := a.loadSettings()
		enabled := 0
		for _, sc := range cfg.MCPServers {
			if sc.Enabled {
				enabled++
			}
		}
		if enabled > 0 {
			a.RefreshMCP()
		}
	}()
}

/* ================= 大模型对话 ================= */

type ChatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Prompt  string    `json:"prompt"`
	History []ChatMsg `json:"history"`
	Model   string    `json:"model"`
}

type ChatResult struct {
	Reply  string `json:"reply"`
	Source string `json:"source"` // "llm" = 真实模型回复;"fallback" = 未配置,由前端本地模拟
	Model  string `json:"model"`
}

// resolveModel 解析请求的模型:设置列表中的真实模型 ID 直接使用;
// 兼容旧档位名(创作版/极速版/深度思考版)映射;未指定时用默认模型,再回退环境变量/内置默认。
func resolveModel(requested string, cfg Settings) string {
	switch strings.TrimSpace(requested) {
	case "":
		if cfg.DefaultModel != "" {
			return cfg.DefaultModel
		}
		if len(cfg.Models) > 0 {
			return cfg.Models[0] // 未设默认模型时取模型列表第一个
		}
		return envOr("WRITING_CAT_MODEL", "deepseek-chat")
	case "深度思考版":
		return envOr("WRITING_CAT_MODEL_DEEP", "deepseek-reasoner")
	case "创作版", "极速版":
		return envOr("WRITING_CAT_MODEL", "deepseek-chat")
	default:
		return strings.TrimSpace(requested)
	}
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// callLLM 非流式 LLM 调用(标题生成/摘要压缩);复用共享连接池客户端
func callLLM(baseURL, apiKey, model, prompt string, history []ChatMsg) (string, error) {
	return callLLMWithCtx(context.Background(), sharedLLMClient120(), baseURL, apiKey, model, prompt, history)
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

// callLLMWithCtx 同 callLLM,但请求挂到 ctx 上(可被 StopStream 取消,如上下文压缩请求)
func callLLMWithCtx(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt string, history []ChatMsg) (string, error) {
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

	payload, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   false,
	})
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
