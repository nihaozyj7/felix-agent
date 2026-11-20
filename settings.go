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

	"felix/agent"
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
	APIServer    string   `json:"apiServer"`    // OpenAI 兼容 API 地址
	APIKey       string   `json:"apiKey"`       // 密钥
	DefaultModel string   `json:"defaultModel"` // 默认对话模型(未显式选择时使用)
	TitleModel   string   `json:"titleModel"`   // 标题/摘要生成模型(建议低成本)
	Models       []string `json:"models"`       // 模型列表
	VisionModels []string `json:"visionModels"` // 支持图片输入的模型列表(模型列表中的子集)
	// 读图专用模型:当前对话模型不支持图片输入时,view_image 交给它代看再回填文字结论。
	// 候选集限定为 VisionModels(必须真能看图);空 = 未配置,view_image 直接报错提示。
	VisionHelperModel string `json:"visionHelperModel"`
	// 支持视频输入的模型列表(models 子集):视频以 video_url part 直接进上下文
	VideoModels []string `json:"videoModels"`
	// 视频代看模型:当前模型不支持视频输入时,view_video / 视频附件交给它代看,
	// 再把文字结论回填给当前模型。候选集限定为 VideoModels(必须真能看视频);
	// 空 = 未配置,此时工具直接报错提示。
	VideoHelperModel string `json:"videoHelperModel"`
	// ffmpeg 可执行文件路径(抽帧/合成/转码都靠它);空 = 自动探测 PATH
	FFmpegPath string `json:"ffmpegPath"`
	// 视频默认抽帧帧率(与 MiMo video_url.fps 同口径,范围 0.1~10,默认 2)
	VideoFps float64 `json:"videoFps"`
	Theme    string  `json:"theme"`         // "dark" | "light"
	FontFamily        string `json:"fontFamily"`    // 字体(系统已安装字体名,空 = 跟随系统)
	CodeCollapsed     bool   `json:"codeCollapsed"` // 代码块默认折叠
	/* ---- 外观(设置重设计 v2:界面字号与气泡字号分离) ---- */
	UIFontSize     int `json:"uiFontSize"`     // 界面字号(px):窗口、侧栏、设置界面
	BubbleFontSize int `json:"bubbleFontSize"` // 气泡字号(px):仅聊天气泡与历史列表
	/* ---- 对话行为 ---- */
	// 回复语言:注入 system prompt 强制模型使用该语言回复(默认为中文)
	Language         string          `json:"language"`
	SendShortcut     string          `json:"sendShortcut"`     // 发送消息快捷键:"enter" | "ctrl" | "shift"
	HistoryLimit     int             `json:"historyLimit"`     // 历史保留条数(0 = 不限制,超限自动清理最旧会话)
	SettingsShortcut *ShortcutConfig `json:"settingsShortcut"` // 打开/关闭设置的自定义快捷键(默认 Ctrl+Alt+K)
	// 提示音开关:开启后授权请求/问卷提问/任务完成播放不同提示音(默认关闭)
	NotifySound bool `json:"notifySound"`
	// 提示音风格(音色):classic | chime | marimba | bell | soft(空 = classic)
	NotifySoundStyle string `json:"notifySoundStyle"`
	// 提示音响度(百分比 20~150,100 = 标准):混在音乐/视频里听不清时可调大
	NotifyVolume int `json:"notifyVolume"`
	/* ---- 生成参数 ---- */
	DefaultThinking string  `json:"defaultThinking"` // 新建对话默认的思考强度 off/low/medium/high(与前端 ThinkingLevel 一致;对话内开关只对当前对话生效)
	Temperature     float64 `json:"temperature"`     // 温度 0-2(默认 0.7,越低越稳定)
	TopP            float64 `json:"topP"`            // 核采样 top_p 0~1(默认 1.0 = 不截断候选池,越低越保守)
	// 上下文数量改为按模型设置:模型名 → {输入上限, 输出上限}(0 = 未设置)
	ModelContexts map[string]ModelContext `json:"modelContexts"`
	// 采样参数按模型设置的覆盖值:模型名 → {温度, top_p};
	// 各项为 ParamInherit(-1)时跟随上面的全局值(温度 0 是合法取值,不能用 0 表示未设置)
	ModelParams map[string]ModelParams `json:"modelParams"`
	// 上下文压缩阈值(%):上下文占比达到该值后触发压缩
	CompressThreshold float64 `json:"compressThreshold"`
	DisableCtxLog bool `json:"disableCtxLog"`
	// 性能埋点(卡顿诊断):记录慢操作、掉帧、长任务与进程资源,
	// 写入数据目录 logs\perf-*.jsonl;流畅时日志几乎不增长
	DisablePerfLog bool `json:"disablePerfLog"`
	/* ---- agent 能力(对话自身即 agent,无独立 agent 定义) ---- */
	PermissionMode  string            `json:"permissionMode"`  // 工具权限模式:"auto" | "ask" | "yolo"
	ToolPermissions map[string]string `json:"toolPermissions"` // 单工具权限覆盖:工具名 → "auto" | "ask"(仅写工具生效)
	DisabledTools   []string          `json:"disabledTools"`   // 禁用的工具名列表(内置名或 mcp__server__tool 全名)
	DisabledSkills  []string          `json:"disabledSkills"`  // 禁用的技能名列表(不再注入 system prompt / 索引)
	AutoContinue    bool              `json:"autoContinue"`    // 回复疑似被中断时自动续跑(默认开启)
	// 后续推荐:回复正常结束后用当前对话模型(关思考)生成几条「用户接下来可能会发」的短句(默认开启)
	FollowupSuggest bool `json:"followupSuggest"`
	MCPServers      []MCPServerConfig `json:"mcpServers"`      // MCP server 列表
	SkillDirs       []string          `json:"skillDirs"`       // skill 目录列表(扫描 */SKILL.md)
	/* ---- 内置 MCP:DeepSeek 网页搜索(按次计费,可关闭) ---- */
	SearchBaseURL        string `json:"searchBaseURL"`        // 搜索服务地址(空 = 官方默认)
	SearchAPIKey         string `json:"searchAPIKey"`         // 搜索密钥(DPAPI 加密落盘,可与对话密钥不同)
	DisableBuiltinSearch bool   `json:"disableBuiltinSearch"` // 关闭内置「DeepSeek 网页搜索」

	// 自动批准模式:开启后新建的对话默认勾选输入区的「自动批准」(已存在的对话不受影响)
	AutoApproveDefault bool `json:"autoApproveDefault"`
}

// ModelContext 单模型的上下文上限(0 表示未设置:输入回退内置模型上下文表,
// 输出未设置时请求不注入 max_tokens,由模型自行决定输出长度)。
type ModelContext struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

// ParamInherit 采样参数的「跟随全局」标记。温度 0 与 top_p(0,1] 都是合法值,
// 所以不能用 0 表示未设置,-1 作哨兵。
const ParamInherit = -1.0

// ModelParams 单模型的采样参数覆盖:-1(ParamInherit)= 跟随全局设置。
type ModelParams struct {
	Temperature float64 `json:"temperature"` // 0~2
	TopP        float64 `json:"topP"`        // (0,1]
}

const settingsFile = "settings.json"

/* 温度默认值:与多数模型的默认一致;仅当用户显式调整(≠默认)时才注入请求,
 * 避免推理模型(如 deepseek-flash 思考模式)与第三方网关拒绝 temperature 参数(400)。 */
const defaultTemperature = agent.DefaultTemperature

/* top_p 默认值:1.0 = 不截断候选池(等价于不传);仅当用户显式调低时才注入请求,
 * 避免与温度双重收敛(候选池被砍掉后「低概率但唯一正确」的 token 先被删),
 * 也避免第三方网关拒绝 top_p 参数(400)。 */
const defaultTopP = agent.DefaultTopP

// settingsDir 返回设置与数据所在的应用目录(%AppData%\Felix)
func settingsDir() (string, error) {
	return appDir()
}

func defaultSettings() Settings {
	return Settings{
		APIServer:      "https://api.deepseek.com/v1",
		Theme:          "dark",
		UIFontSize:     14,
		BubbleFontSize: 15,
		Language:       "中文",
		SendShortcut:   "enter",
		HistoryLimit:   0, // 默认不限制历史保留
		SettingsShortcut: &ShortcutConfig{
			Ctrl: true, Alt: true, Shift: false, Meta: false, Code: "KeyK",
		},
		DefaultThinking: "medium",
		Temperature:     defaultTemperature,
		TopP:            defaultTopP,
		// 上下文上限按模型设置(空 = 输入回退内置模型上下文表);压缩阈值默认 70%
		ModelContexts:     map[string]ModelContext{},
		ModelParams:       map[string]ModelParams{},
		CompressThreshold: 70,
		NotifyVolume:      100,
		Models:            []string{},
		VisionModels:      []string{},
		VideoModels:       []string{},
		VideoFps:          defaultVideoFps,
		CodeCollapsed:     true,
		PermissionMode:    "auto", // 默认工具自动执行(仅限工作区内写入)
		ToolPermissions:   map[string]string{},
		DisabledTools:     []string{},
		DisabledSkills:    []string{},
		AutoContinue:      true, // 回复疑似被中断时自动续跑(默认开启)
		FollowupSuggest:   true, // 回复结束后推荐几条可一键发送的追问(默认开启)
		MCPServers:        []MCPServerConfig{},
		SkillDirs:         []string{},
	}
}

// legacyToolRename 工具改名迁移表:旧内置工具名 → 新名。
// 读取设置时把 ToolPermissions / DisabledTools 中的旧名替换为新名,
// 保证用户已有的单工具权限与禁用配置在工具改名后不失效。
// 后续工具改名时在此追加一行即可(与各 dev/tool-rename-* 分支同步)。
var legacyToolRename = map[string]string{
	"list_dir":        "ls",
	"read_file":       "read",
	"replace_in_file": "edit",
	"write_file":      "write",
	"write_files":     "write",
	"edit_files":      "edit",
	"replace":         "edit",
	"multi_edit":      "edit",
}

// migrateLegacyToolNames 把旧工具名配置迁移到新名(在 normalizeAgentSettings 开头调用)
func migrateLegacyToolNames(cfg *Settings) {
	if len(legacyToolRename) == 0 {
		return
	}
	for k, v := range cfg.ToolPermissions {
		if nk, ok := legacyToolRename[k]; ok {
			delete(cfg.ToolPermissions, k)
			if _, exists := cfg.ToolPermissions[nk]; !exists {
				cfg.ToolPermissions[nk] = v
			}
		}
	}
	for i, n := range cfg.DisabledTools {
		if nk, ok := legacyToolRename[n]; ok {
			cfg.DisabledTools[i] = nk
		}
	}
}

// normalizeAgentSettings 规范化 agent 能力相关字段(防御旧配置/脏数据)
func normalizeAgentSettings(cfg *Settings) {
	migrateLegacyToolNames(cfg)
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
	// MCP server 名称:空名自动生成;重名加序号。**不在此清洗名字**——
	// 中文等非法字符保留原名落盘(用户配置可见),仅在运行时由 mcpToolName
	// 拼装工具名时做 base64 清洗(mcp.go),保证 OpenAI 工具名合法。
	used := map[string]bool{}
	seq := 0
	for i := range cfg.MCPServers {
		n := strings.TrimSpace(cfg.MCPServers[i].Name)
		if n == "" {
			seq++
			n = fmt.Sprintf("mcp-server-%d", seq)
		}
		cfg.MCPServers[i].Name = n
		if used[n] {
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
	// 回复语言:空值/空白回退默认中文
	if strings.TrimSpace(cfg.Language) == "" {
		cfg.Language = "中文"
	}
	if cfg.SettingsShortcut == nil || strings.TrimSpace(cfg.SettingsShortcut.Code) == "" {
		cfg.SettingsShortcut = &ShortcutConfig{Ctrl: true, Alt: true, Code: "KeyK"}
	}
	if cfg.Temperature < 0 || cfg.Temperature > 2 {
		cfg.Temperature = defaultTemperature
	}
	// top_p 合法区间 (0,1]:0 会把候选词删空,越界值一律回退默认 1.0(不截断)
	if cfg.TopP <= 0 || cfg.TopP > 1 {
		cfg.TopP = defaultTopP
	}
	// 默认思考强度:仅接受 off/low/medium/high 四档,其余(含旧 bool 值残留)回退 medium
	switch cfg.DefaultThinking {
	case "off", "low", "medium", "high":
	default:
		cfg.DefaultThinking = "medium"
	}
	if cfg.CompressThreshold < 0 || cfg.CompressThreshold > 100 {
		cfg.CompressThreshold = 70
	}
	// 提示音响度:20~150 之间有效;0(旧配置缺字段)与越界值回退标准音量 100
	if cfg.NotifyVolume < 20 || cfg.NotifyVolume > 150 {
		cfg.NotifyVolume = 100
	}
	normalizeModelContexts(cfg)
	normalizeModelParams(cfg)
}

// normalizeModelContexts 清理按模型上下文配置:只保留 models 中实际存在的模型
// (防止删除模型后配置残留),输入上限 <1024 与输出上限 <1 视为未设置,
// 两者都未设置的条目整体删除,避免 settings.json 里堆积空壳。
func normalizeModelContexts(cfg *Settings) {
	allowed := make(map[string]bool, len(cfg.Models))
	for _, m := range cfg.Models {
		allowed[m] = true
	}
	out := make(map[string]ModelContext, len(cfg.ModelContexts))
	for name, mc := range cfg.ModelContexts {
		name = strings.TrimSpace(name)
		if name == "" || !allowed[name] {
			continue
		}
		if mc.Input < 1024 {
			mc.Input = 0
		}
		if mc.Output < 1 {
			mc.Output = 0
		}
		if mc.Input == 0 && mc.Output == 0 {
			continue
		}
		out[name] = mc
	}
	cfg.ModelContexts = out
}

// normalizeModelParams 清理按模型的采样参数配置:只保留 models 中实际存在的模型,
// 越界值回退「跟随全局」,两项都跟随的条目整体删除,避免 settings.json 堆积空壳。
func normalizeModelParams(cfg *Settings) {
	allowed := make(map[string]bool, len(cfg.Models))
	for _, m := range cfg.Models {
		allowed[m] = true
	}
	out := make(map[string]ModelParams, len(cfg.ModelParams))
	for name, mp := range cfg.ModelParams {
		name = strings.TrimSpace(name)
		if name == "" || !allowed[name] {
			continue
		}
		if mp.Temperature < 0 || mp.Temperature > 2 {
			mp.Temperature = ParamInherit
		}
		if mp.TopP <= 0 || mp.TopP > 1 {
			mp.TopP = ParamInherit
		}
		if mp.Temperature == ParamInherit && mp.TopP == ParamInherit {
			continue
		}
		out[name] = mp
	}
	cfg.ModelParams = out
}

func (a *App) loadSettings() Settings {
	cfg := defaultSettings()
	dir, err := settingsDir()
	if err == nil {
		if data, err := os.ReadFile(filepath.Join(dir, settingsFile)); err == nil {
			_ = json.Unmarshal(data, &cfg)
		}
	}
	// 密钥:DPAPI 密文解密供内存使用(解密失败说明密文损坏/跨用户读取,置空密钥,
	// 避免拿密文当密钥调 LLM;密文由 SaveConfig 加密落盘,loadSettings 不做迁移)
	cfg.APIKey = decodeSecret(cfg.APIKey)
	cfg.SearchAPIKey = decodeSecret(cfg.SearchAPIKey)
	cfg.Models = normalizeModels(cfg.Models)
	if len(cfg.Models) == 0 {
		cfg.Models = defaultSettings().Models
	}
	cfg.VisionModels = normalizeVisionModels(cfg.VisionModels, cfg.Models)
	cfg.VisionHelperModel = normalizeVisionHelper(cfg.VisionHelperModel, cfg.VisionModels)
	cfg.VideoModels = normalizeVideoModels(cfg.VideoModels, cfg.Models)
	cfg.VideoHelperModel = normalizeVideoHelper(cfg.VideoHelperModel, cfg.VideoModels)
	cfg.VideoFps = normalizeVideoFps(cfg.VideoFps)
	cfg.FFmpegPath = strings.TrimSpace(cfg.FFmpegPath)
	if cfg.DefaultModel != "" && !slices.Contains(cfg.Models, cfg.DefaultModel) {
		cfg.DefaultModel = ""
	}
	if cfg.Theme != "light" {
		cfg.Theme = "dark"
	}
	normalizeDisplaySettings(&cfg)
	normalizeAgentSettings(&cfg)
	return cfg
}

// normalizeModels 过滤模型列表:去除空白项并去重(保序)。
// 空字符串/纯空白模型名会让前端下拉框渲染出空白选项,点击后仅回退默认模型
// 却无法移除,故在读取与保存设置时统一清理。
func normalizeModels(models []string) []string {
	seen := make(map[string]bool, len(models))
	out := make([]string, 0, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// normalizeVisionModels 清理图片输入模型列表:去重去空,并只保留 models 中
// 实际存在的项(防止用户删除某模型后,其「图片输入」标记残留)。
func normalizeVisionModels(vision, models []string) []string {
	allowed := make(map[string]bool, len(models))
	for _, m := range models {
		allowed[m] = true
	}
	seen := make(map[string]bool, len(vision))
	out := make([]string, 0, len(vision))
	for _, m := range vision {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] || !allowed[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// normalizeVisionHelper 读图模型必须落在 VisionModels 内:它要真能看图,
// 否则 view_image 转调它只会拿到「我看不了图」的回答。不满足时清空(工具会提示未配置)。
func normalizeVisionHelper(helper string, vision []string) string {
	helper = strings.TrimSpace(helper)
	if helper == "" || !slices.Contains(vision, helper) {
		return ""
	}
	return helper
}

/* ---------------- 视频能力设置 ---------------- */

// defaultVideoFps 视频默认抽帧帧率(与 MiMo video_url.fps 默认值一致)。
const defaultVideoFps = 2.0

// videoFpsRange 允许的抽帧帧率范围(与 MiMo 文档 fps ∈ [0.1, 10] 一致)。
const (
	minVideoFps = 0.1
	maxVideoFps = 10.0
)

// normalizeVideoModels 清理视频输入模型列表:去重去空,并只保留 models 中实际存在的项
// (与 normalizeVisionModels 同规则:用户删掉模型后,其「视频输入」标记不该残留)。
func normalizeVideoModels(video, models []string) []string {
	return normalizeVisionModels(video, models)
}

// normalizeVideoHelper 视频代看模型必须落在 VideoModels 内(必须真能看视频)。
func normalizeVideoHelper(helper string, video []string) string {
	helper = strings.TrimSpace(helper)
	if helper == "" || !slices.Contains(video, helper) {
		return ""
	}
	return helper
}

// normalizeVideoFps 抽帧帧率兜底:0 = 未设置取默认;越界(0.1~10)夹到边界。
func normalizeVideoFps(fps float64) float64 {
	if fps <= 0 {
		return defaultVideoFps
	}
	if fps < minVideoFps {
		return minVideoFps
	}
	if fps > maxVideoFps {
		return maxVideoFps
	}
	return fps
}

// GetConfig 返回当前设置(启动时前端调用)
func (a *App) GetConfig() Settings {
	return a.loadSettings()
}

/* ---------------- 保存设置:防误覆盖 ---------------- */

// settingsBackupFile 保存前留存的上一版设置(误写后可改回原名恢复)
const settingsBackupFile = settingsFile + ".bak"

// readStoredSettingsRaw 读磁盘上的原始设置(不解密密钥、不做规范化),
// 只用于判断「盘上是否已有用户配置」。
func readStoredSettingsRaw(dir string) (Settings, bool) {
	data, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil {
		return Settings{}, false
	}
	var cfg Settings
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Settings{}, false
	}
	return cfg, true
}

// isBlankShellSettings 判断设置是否为「空壳」:API 地址、密钥、模型列表与默认模型全空,
// 典型的零值 Settings(如测试里 SaveConfig(Settings{DisablePerfLog: true}))。
// 正常保存不会命中:前端 normalizeSettings 会给空地址兜底默认值;用户即便清空密钥,
// 模型列表通常也还在。
func isBlankShellSettings(cfg Settings) bool {
	return strings.TrimSpace(cfg.APIServer) == "" &&
		strings.TrimSpace(cfg.APIKey) == "" &&
		len(normalizeModels(cfg.Models)) == 0 &&
		strings.TrimSpace(cfg.DefaultModel) == ""
}

// SaveConfig 保存设置
func (a *App) SaveConfig(cfg Settings) error {
	dir, err := settingsDir()
	if err != nil {
		return err
	}
	// 空壳覆盖守卫:盘上已有用户配置时,拒绝用零值设置整份覆盖。
	// SaveConfig 是整文件覆盖写,一份零值 Settings 会把 API 地址、密钥、模型列表
	// 一起抹掉;历史上有个测试忘了隔离 APPDATA,跑一次 go test 用户就得重配密钥。
	if isBlankShellSettings(cfg) {
		if old, ok := readStoredSettingsRaw(dir); ok && !isBlankShellSettings(old) {
			return fmt.Errorf("拒绝保存:新设置为空(API 地址、密钥、模型列表全空),"+
				"而 %s 已有配置,疑似误传零值设置", settingsFile)
		}
	}
	cfg.Models = normalizeModels(cfg.Models)
	if len(cfg.Models) == 0 {
		cfg.Models = []string{}
	}
	cfg.VisionModels = normalizeVisionModels(cfg.VisionModels, cfg.Models)
	cfg.VisionHelperModel = normalizeVisionHelper(cfg.VisionHelperModel, cfg.VisionModels)
	cfg.VideoModels = normalizeVideoModels(cfg.VideoModels, cfg.Models)
	cfg.VideoHelperModel = normalizeVideoHelper(cfg.VideoHelperModel, cfg.VideoModels)
	cfg.VideoFps = normalizeVideoFps(cfg.VideoFps)
	cfg.FFmpegPath = strings.TrimSpace(cfg.FFmpegPath)
	if cfg.DefaultModel != "" && !slices.Contains(cfg.Models, cfg.DefaultModel) {
		cfg.DefaultModel = ""
	}
	if cfg.Theme != "light" && cfg.Theme != "dark" {
		cfg.Theme = "dark"
	}
	normalizeDisplaySettings(&cfg)
	normalizeAgentSettings(&cfg)
	// API 密钥加密落盘:前端拿到的是解密后的明文,写入前转 DPAPI 密文;
	// 已是密文(防御性)则跳过。DPAPI 加密失败时拒绝保存(返回错误),
	// 避免明文密钥落盘(密钥始终以 DPAPI 密文形式写入磁盘)
	for _, p := range []*string{&cfg.APIKey, &cfg.SearchAPIKey} {
		enc, err := encodeSecret(*p)
		if err != nil {
			return err
		}
		*p = enc
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	// 覆写前留存上一版:守卫只是第一道防线,用户改坏配置也能就地回滚
	path := filepath.Join(dir, settingsFile)
	if old, rerr := os.ReadFile(path); rerr == nil && len(old) > 0 {
		_ = os.WriteFile(filepath.Join(dir, settingsBackupFile), old, 0o644)
	}
	return os.WriteFile(path, data, 0o644)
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

/* ================= 密钥加解密(DPAPI 密文落盘) ================= */

// decodeSecret 解密 DPAPI 密文;明文原样返回,密文损坏/跨用户读取时返回空
// (避免把密文当密钥使用)。
func decodeSecret(s string) string {
	if !strings.HasPrefix(s, secretPrefix) {
		return s
	}
	plain, err := dpapiDecrypt(strings.TrimPrefix(s, secretPrefix))
	if err != nil {
		return ""
	}
	return plain
}

// encodeSecret 把明文密钥转成 DPAPI 密文;空值与已是密文的输入原样返回。
// 加密失败时返回错误,由调用方拒绝保存(避免明文落盘)。
func encodeSecret(s string) (string, error) {
	if s == "" || strings.HasPrefix(s, secretPrefix) {
		return s, nil
	}
	enc, err := dpapiEncrypt(s)
	if err != nil {
		return "", err
	}
	return secretPrefix + enc, nil
}
