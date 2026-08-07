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

// ShortcutConfig 快捷键组合(与 KeyboardEvent.code 对应)
type ShortcutConfig struct {
	Ctrl  bool   `json:"ctrl"`
	Alt   bool   `json:"alt"`
	Shift bool   `json:"shift"`
	Meta  bool   `json:"meta"`
	Code  string `json:"code"` // 如 "KeyK" / "Comma" / "KeyB"
}

type Settings struct {
	APIServer     string   `json:"apiServer"`     // OpenAI 兼容 API 地址
	APIKey        string   `json:"apiKey"`        // 密钥
	DefaultModel  string   `json:"defaultModel"`  // 默认对话模型(未显式选择时使用)
	TitleModel    string   `json:"titleModel"`    // 标题/摘要生成模型(建议低成本)
	Models        []string `json:"models"`        // 模型列表
	FontSize      int      `json:"fontSize"`      // 全局字号(px,旧字段:仍作用于整体,前端新 UI 改走 UIFontSize)
	Theme         string   `json:"theme"`         // "dark" | "light"
	FontFamily    string   `json:"fontFamily"`    // 字体(key,前端映射 CSS)
	CodeCollapsed *bool    `json:"codeCollapsed"` // 代码块默认折叠(指针:兼容旧配置缺省 true)
	/* ---- 外观(设置重设计 v2:界面字号与气泡字号分离) ---- */
	UIFontSize     int `json:"uiFontSize"`     // 界面字号(px):窗口、侧栏、设置界面
	BubbleFontSize int `json:"bubbleFontSize"` // 气泡字号(px):仅聊天气泡与历史列表
	/* ---- 对话行为 ---- */
	// 回复语言:注入 system prompt 强制模型使用该语言回复(默认为中文)
	Language         string          `json:"language"`
	SendShortcut     string          `json:"sendShortcut"`     // 发送消息快捷键:"enter" | "ctrl" | "shift"
	HistoryLimit     int             `json:"historyLimit"`     // 历史保留条数(0 = 不限制,超限自动清理最旧会话)
	SettingsShortcut *ShortcutConfig `json:"settingsShortcut"` // 打开/关闭设置的自定义快捷键(默认 Ctrl+Alt+K)
	/* ---- 生成参数 ---- */
	DefaultThinking bool    `json:"defaultThinking"` // 新建对话默认的思考模式(对话内开关只对当前对话生效)
	Temperature     float64 `json:"temperature"`     // 温度 0-2(默认 0.7,越低越稳定)
	// 上下文数量(token 上限):"auto" = 按内置模型上下文表自动匹配,数字 = 用户自定义
	ContextLimit any `json:"contextLimit"`
	// 上下文压缩阈值(%):上下文占比达到该值后触发压缩(UI 先行,压缩逻辑暂未实现)
	CompressThreshold float64 `json:"compressThreshold"`
	/* ---- 向量模型(应用级记忆语义检索嵌入;留空继承对话配置) ---- */
	EmbeddingServer string `json:"embeddingServer"` // 向量 API 地址,如 https://api.siliconflow.cn/v1
	EmbeddingKey    string `json:"embeddingKey"`    // 向量 API 密钥(DPAPI 加密落盘,同 apiKey)
	EmbeddingModel  string `json:"embeddingModel"`  // 向量模型名,如 BAAI/bge-m3、text-embedding-3-small
	/* ---- agent 能力(对话自身即 agent,无独立 agent 定义) ---- */
	PermissionMode  string            `json:"permissionMode"`  // 工具权限模式:"auto" | "ask" | "yolo"
	ToolPermissions map[string]string `json:"toolPermissions"` // 单工具权限覆盖:工具名 → "auto" | "ask"(仅写工具生效)
	DisabledTools   []string          `json:"disabledTools"`   // 禁用的工具名列表(内置名或 mcp__server__tool 全名)
	DisabledSkills  []string          `json:"disabledSkills"`  // 禁用的技能名列表(不再注入 system prompt / 索引)
	MCPServers      []MCPServerConfig `json:"mcpServers"`      // MCP server 列表
	SkillDirs       []string          `json:"skillDirs"`       // skill 目录列表(扫描 */SKILL.md)
	// 单次提问的工具循环轮数上限(默认 50,范围 1-1000;旧值 1000 过大,
	// 配合循环检测与上下文压缩,防止工具调用把上下文撑爆)
	MaxRounds int `json:"maxRounds"`
}

const settingsFile = "settings.json"

/* 温度默认值:与多数模型的默认一致;仅当用户显式调整(≠默认)时才注入请求,
 * 避免 deepseek-reasoner 等推理模型/第三方网关拒绝 temperature 参数(400)。 */
const defaultTemperature = 0.7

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
		UIFontSize:     14,
		BubbleFontSize: 15,
		Language:       "中文",
		SendShortcut:   "enter",
		HistoryLimit:   0, // 默认不限制历史保留
		SettingsShortcut: &ShortcutConfig{
			Ctrl: true, Alt: true, Shift: false, Meta: false, Code: "KeyK",
		},
		DefaultThinking: true,
		Temperature:     defaultTemperature,
		// 上下文默认 auto(按内置模型上下文表);压缩阈值默认 70%
		ContextLimit:      "auto",
		CompressThreshold: 70,
		Models:          []string{},
		CodeCollapsed:   &trueVal,
		PermissionMode:  "auto", // 默认工具自动执行(仅限工作区内写入)
		ToolPermissions: map[string]string{},
		DisabledTools:   []string{},
		DisabledSkills:  []string{},
		MCPServers:      []MCPServerConfig{},
		SkillDirs:       []string{},
		MaxRounds:       50, // 单次提问工具循环上限(旧 1000 过大,配合压缩防止上下文爆炸)
	}
}

// normalizeAgentSettings 规范化 agent 能力相关字段(防御旧配置/脏数据)
func normalizeAgentSettings(cfg *Settings) {
	switch cfg.PermissionMode {
	case "ask", "yolo":
	default:
		cfg.PermissionMode = "auto"
	}
	if cfg.ToolPermissions == nil {
		cfg.ToolPermissions = map[string]string{}
	}
	for k, v := range cfg.ToolPermissions {
		if v != "auto" && v != "ask" {
			delete(cfg.ToolPermissions, k)
		}
	}
	if cfg.DisabledTools == nil {
		cfg.DisabledTools = []string{}
	}
	if cfg.DisabledSkills == nil {
		cfg.DisabledSkills = []string{}
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = []MCPServerConfig{}
	}
	if cfg.SkillDirs == nil {
		cfg.SkillDirs = []string{}
	}
	if cfg.MaxRounds < 1 || cfg.MaxRounds > 1000 {
		cfg.MaxRounds = 50
	}
	// MCP server 名称:空名自动生成;非法字符(工具名仅允许 ^[a-zA-Z0-9_-]{1,64}$)
	// 会破坏整个对话请求,直接清洗为合法名(中文名 → base64 编码形式保持唯一)。
	used := map[string]bool{}
	seq := 0
	for i := range cfg.MCPServers {
		n := strings.TrimSpace(cfg.MCPServers[i].Name)
		if n == "" {
			seq++
			n = fmt.Sprintf("mcp-server-%d", seq)
		}
		cfg.MCPServers[i].Name = sanitizeMCPName(n)
		if used[cfg.MCPServers[i].Name] {
			seq++
			cfg.MCPServers[i].Name = fmt.Sprintf("mcp-server-%d", seq)
		}
		used[cfg.MCPServers[i].Name] = true
	}
}

// normalizeDisplaySettings 规范化外观/对话/生成参数字段(旧配置缺省补默认值)
func normalizeDisplaySettings(cfg *Settings) {
	if cfg.UIFontSize < 12 || cfg.UIFontSize > 20 {
		cfg.UIFontSize = 14
	}
	if cfg.BubbleFontSize < 12 || cfg.BubbleFontSize > 24 {
		cfg.BubbleFontSize = 15
	}
	switch cfg.SendShortcut {
	case "ctrl", "shift":
	default:
		cfg.SendShortcut = "enter"
	}
	if cfg.HistoryLimit < 0 {
		cfg.HistoryLimit = 0
	}
	// 回复语言:空值/空白回退默认中文(旧配置无此字段)
	if strings.TrimSpace(cfg.Language) == "" {
		cfg.Language = "中文"
	}
	if cfg.SettingsShortcut == nil || strings.TrimSpace(cfg.SettingsShortcut.Code) == "" {
		cfg.SettingsShortcut = &ShortcutConfig{Ctrl: true, Alt: true, Code: "KeyK"}
	}
	if cfg.Temperature < 0 || cfg.Temperature > 2 {
		cfg.Temperature = defaultTemperature
	}
	// 上下文数量:"auto" 或 ≥1024 的数字;其余置回 auto
	switch v := cfg.ContextLimit.(type) {
	case string:
		if v != "auto" {
			cfg.ContextLimit = "auto"
		}
	case float64:
		if v < 1024 {
			cfg.ContextLimit = "auto"
		}
	default:
		cfg.ContextLimit = "auto"
	}
	if cfg.CompressThreshold < 0 || cfg.CompressThreshold > 100 {
		cfg.CompressThreshold = 70
	}
}

func (a *App) loadSettings() Settings {
	cfg := defaultSettings()
	dir, err := settingsDir()
	if err == nil {
		if data, err := os.ReadFile(filepath.Join(dir, settingsFile)); err == nil {
			_ = json.Unmarshal(data, &cfg)
			// 设置重设计 v2:旧配置只有 fontSize(全局字号),无 uiFontSize 字段
			// → 把旧字号迁移为「界面字号」,避免升级后静默回退默认 14
			var keys map[string]json.RawMessage
			if json.Unmarshal(data, &keys) == nil {
				if _, ok := keys["uiFontSize"]; !ok && cfg.FontSize >= 12 && cfg.FontSize <= 20 {
					cfg.UIFontSize = cfg.FontSize
				}
			}
		}
	}
	// 密钥:旧配置明文 → 立即迁移为 DPAPI 密文落盘;密文 → 解密供内存使用
	// (加密失败时保持内存明文但不主动重写文件,避免 fail-open 扩增明文落盘;
	// 解密失败说明密文损坏/跨用户读取,置空密钥,避免拿密文当密钥调 LLM)
	// 密钥:旧配置明文 → 立即迁移为 DPAPI 密文落盘;密文 → 解密供内存使用
	// (加密失败时保持内存明文但不主动重写文件,避免 fail-open 扩增明文落盘;
	// 解密失败说明密文损坏/跨用户读取,置空密钥,避免拿密文当密钥调 LLM)
	// encCfg 保留磁盘原始值,仅各加密分支把对应字段替换为密文,最后一次性写盘
	// (避免 apiKey / embeddingKey 两条迁移路径各自写盘时互相覆盖回明文)。
	encCfg := cfg
	needRewrite := false
	if cfg.APIKey != "" {
		if strings.HasPrefix(cfg.APIKey, secretPrefix) {
			if plain, derr := dpapiDecrypt(strings.TrimPrefix(cfg.APIKey, secretPrefix)); derr == nil {
				cfg.APIKey = plain
			} else {
				cfg.APIKey = ""
			}
		} else if enc, eerr := dpapiEncrypt(cfg.APIKey); eerr == nil && dir != "" {
			encCfg.APIKey = secretPrefix + enc
			needRewrite = true
		}
	}
	// 向量模型密钥:与 apiKey 同一套 DPAPI 加解密(明文/密文迁移逻辑一致)
	if cfg.EmbeddingKey != "" {
		if strings.HasPrefix(cfg.EmbeddingKey, secretPrefix) {
			if plain, derr := dpapiDecrypt(strings.TrimPrefix(cfg.EmbeddingKey, secretPrefix)); derr == nil {
				cfg.EmbeddingKey = plain
			} else {
				cfg.EmbeddingKey = ""
			}
		} else if enc, eerr := dpapiEncrypt(cfg.EmbeddingKey); eerr == nil && dir != "" {
			encCfg.EmbeddingKey = secretPrefix + enc
			needRewrite = true
		}
	}
	if needRewrite {
		if data, merr := json.MarshalIndent(encCfg, "", "  "); merr == nil {
			_ = os.WriteFile(filepath.Join(dir, settingsFile), data, 0o644)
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
	normalizeDisplaySettings(&cfg)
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
	normalizeDisplaySettings(&cfg)
	normalizeAgentSettings(&cfg)
	// API 密钥加密落盘:前端拿到的是解密后的明文,写入前转 DPAPI 密文;
	// 已是密文(防御性)则跳过。DPAPI 加密失败时拒绝保存(返回错误),
	// 避免明文密钥落盘(与 loadSettings 迁移期的 fail-closed 一致)。
	if cfg.APIKey != "" && !strings.HasPrefix(cfg.APIKey, secretPrefix) {
		enc, err := dpapiEncrypt(cfg.APIKey)
		if err != nil {
			return err
		}
		cfg.APIKey = secretPrefix + enc
	}
	// 向量模型密钥:同一套 DPAPI 加密落盘
	if cfg.EmbeddingKey != "" && !strings.HasPrefix(cfg.EmbeddingKey, secretPrefix) {
		enc, err := dpapiEncrypt(cfg.EmbeddingKey)
		if err != nil {
			return err
		}
		cfg.EmbeddingKey = secretPrefix + enc
	}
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
