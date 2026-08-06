package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

/* ================= 应用设置(持久化到用户配置目录) ================= */

// MCPServerConfig 一个 MCP server 接入配置(stdio / http / sse)
type MCPServerConfig struct {
	Name    string            `json:"name"`    // 唯一名,工具命名 mcp__<name>__<tool>
	Type    string            `json:"type"`    // "stdio" | "http" | "sse"
	Command string            `json:"command"` // stdio:可执行文件
	Args    []string          `json:"args"`    // stdio:参数
	Env     map[string]string `json:"env"`     // stdio:附加环境变量
	URL     string            `json:"url"`     // http/sse:远程地址
	Headers map[string]string `json:"headers"` // http/sse:静态请求头
	Enabled bool              `json:"enabled"` // 是否启用(启用后连接并暴露工具)
}

type Settings struct {
	APIServer     string   `json:"apiServer"`     // OpenAI 兼容 API 地址
	APIKey        string   `json:"apiKey"`        // 密钥
	DefaultModel  string   `json:"defaultModel"`  // 默认对话模型(未显式选择时使用)
	TitleModel    string   `json:"titleModel"`    // 标题/摘要生成模型(建议低成本)
	Models        []string `json:"models"`        // 模型列表
	FontSize      int      `json:"fontSize"`      // 全局字号(px)
	Theme         string   `json:"theme"`         // "dark" | "light"
	FontFamily    string   `json:"fontFamily"`    // 字体(key,前端映射 CSS)
	CodeCollapsed *bool    `json:"codeCollapsed"` // 代码块默认折叠(指针:兼容旧配置缺省 true)
	/* ---- agent 能力(对话自身即 agent,无独立 agent 定义) ---- */
	PermissionMode string            `json:"permissionMode"` // 工具权限模式:"auto" | "ask" | "yolo"
	DisabledTools  []string          `json:"disabledTools"`  // 禁用的工具名列表(内置名或 mcp__server__tool 全名)
	MCPServers     []MCPServerConfig `json:"mcpServers"`     // MCP server 列表
	SkillDirs      []string          `json:"skillDirs"`      // skill 目录列表(扫描 */SKILL.md)
}

const settingsFile = "settings.json"

func settingsDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "nyaachat")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func defaultSettings() Settings {
	trueVal := true
	return Settings{
		APIServer:      "https://api.deepseek.com/v1",
		Theme:          "dark",
		FontSize:       14,
		Models:         []string{},
		CodeCollapsed:  &trueVal,
		PermissionMode: "auto", // 默认工具自动执行(仅限工作区内写入)
		DisabledTools:  []string{},
		MCPServers:     []MCPServerConfig{},
		SkillDirs:      []string{},
	}
}

// normalizeAgentSettings 规范化 agent 能力相关字段(防御旧配置/脏数据)
func normalizeAgentSettings(cfg *Settings) {
	switch cfg.PermissionMode {
	case "ask", "yolo":
	default:
		cfg.PermissionMode = "auto"
	}
	if cfg.DisabledTools == nil {
		cfg.DisabledTools = []string{}
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = []MCPServerConfig{}
	}
	if cfg.SkillDirs == nil {
		cfg.SkillDirs = []string{}
	}
}

func (a *App) loadSettings() Settings {
	cfg := defaultSettings()
	dir, err := settingsDir()
	if err == nil {
		if data, err := os.ReadFile(filepath.Join(dir, settingsFile)); err == nil {
			_ = json.Unmarshal(data, &cfg)
		}
	}
	if len(cfg.Models) == 0 {
		cfg.Models = defaultSettings().Models
	}
	if cfg.DefaultModel != "" && !slices.Contains(cfg.Models, cfg.DefaultModel) {
		cfg.DefaultModel = ""
	}
	if cfg.Theme != "light" {
		cfg.Theme = "dark"
	}
	if cfg.FontSize < 14 || cfg.FontSize > 24 {
		cfg.FontSize = 14
	}
	// 旧配置无 codeCollapsed 字段 → 默认折叠
	if cfg.CodeCollapsed == nil {
		trueVal := true
		cfg.CodeCollapsed = &trueVal
	}
	normalizeAgentSettings(&cfg)
	return cfg
}

// GetConfig 返回当前设置(启动时前端调用)
func (a *App) GetConfig() Settings {
	return a.loadSettings()
}

// SaveConfig 保存设置
func (a *App) SaveConfig(cfg Settings) error {
	dir, err := settingsDir()
	if err != nil {
		return err
	}
	if len(cfg.Models) == 0 {
		cfg.Models = []string{}
	}
	if cfg.DefaultModel != "" && !slices.Contains(cfg.Models, cfg.DefaultModel) {
		cfg.DefaultModel = ""
	}
	if cfg.FontSize < 14 || cfg.FontSize > 24 {
		cfg.FontSize = 14
	}
	if cfg.Theme != "light" && cfg.Theme != "dark" {
		cfg.Theme = "dark"
	}
	normalizeAgentSettings(&cfg)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, settingsFile), data, 0o644)
}

/* ================= 拉取模型列表(GET /models,OpenAI 兼容) ================= */

type ModelListRequest struct {
	BaseURL string `json:"baseURL"`
	APIKey  string `json:"apiKey"`
}

type ModelListResult struct {
	Models []string `json:"models"`
	Error  string   `json:"error"`
}

// FetchModels 通过 /models 接口拉取模型列表
func (a *App) FetchModels(req ModelListRequest) ModelListResult {
	baseURL := strings.TrimRight(req.BaseURL, "/")
	apiKey := strings.TrimSpace(req.APIKey)
	if baseURL == "" {
		return ModelListResult{Error: "请先填写 API 地址"}
	}
	if apiKey == "" {
		return ModelListResult{Error: "请先填写 API 密钥"}
	}

	httpReq, err := http.NewRequest(http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return ModelListResult{Error: err.Error()}
	}
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return ModelListResult{Error: "请求失败:" + err.Error()}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return ModelListResult{Error: err.Error()}
	}
	if resp.StatusCode != http.StatusOK {
		return ModelListResult{Error: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))}
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return ModelListResult{Error: "响应解析失败:" + err.Error()}
	}
	seen := map[string]bool{}
	models := []string{}
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id != "" && !seen[id] {
			seen[id] = true
			models = append(models, id)
		}
	}
	if len(models) == 0 {
		return ModelListResult{Error: "未获取到任何模型"}
	}
	return ModelListResult{Models: models}
}
