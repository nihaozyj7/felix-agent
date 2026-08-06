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
		APIServer:     "https://api.deepseek.com/v1",
		Theme:         "dark",
		FontSize:      14,
		Models:        []string{},
		CodeCollapsed: &trueVal,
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
