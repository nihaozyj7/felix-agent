package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"felix/ctxlog"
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
	// 压缩专用模型:上下文压缩子 agent 调用的模型(建议低价快模型)。
	// 硬约束:它的上下文窗口必须 ≥ 当前对话模型窗口——压缩要把被压内容整段读进来,
	// 小窗口模型反而更慢更依赖分段。不满足时自动回退当前对话模型(见
	// resolveCompactionModel),不是静默选用。候选集限定为 Models。
	CompactModel string `json:"compactModel"`
	// LoopLevel 为 fast/standard/strict。验收轮次由档位固定推导，不设 token 预算。
	LoopLevel     string `json:"loopLevel"`
	LoopRounds    int    `json:"loopRounds"`    // 旧配置兼容/展示，保存时与 LoopLevel 同步
	LoopModel     string `json:"loopModel"`     // 空值跟随当前对话模型
	Theme         string `json:"theme"`         // "dark" | "light"
	FontFamily    string `json:"fontFamily"`    // 字体(系统已安装字体名,空 = 跟随系统)
	CodeCollapsed bool   `json:"codeCollapsed"` // 代码块默认折叠
	// 启动模式:"new" = 打开新对话(默认) | "last" = 恢复上次关闭时的对话。
	// 字段必须存在于本结构体:缺了它 JSON 序列化/反序列化会静默丢弃该键(前端
	// 改完设置一次落盘就变回默认值,曾表现为「启动模式保存不住」)。
	StartMode string `json:"startMode"`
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
	TitleThinking        string `json:"titleThinking"`
	VisionHelperThinking string `json:"visionHelperThinking"`
	CompactThinking      string `json:"compactThinking"`
	LoopThinking         string `json:"loopThinking"`
	DefaultThinking      string `json:"defaultThinking"` // 新建对话默认的思考强度 off/low/medium/high/xhigh/max(与前端 ThinkingLevel 一致;对话内开关只对当前对话生效)
	// 上下文数量改为按模型设置:模型名 → {输入上限, 输出上限}(0 = 未设置)
	ModelContexts map[string]ModelContext `json:"modelContexts"`
	// 上下文压缩阈值(%):上下文占比达到该值后触发压缩
	CompressThreshold float64 `json:"compressThreshold"`
	DisableCtxLog     bool    `json:"disableCtxLog"`
	// 性能埋点(卡顿诊断):记录慢操作、掉帧、长任务与进程资源,
	// 写入数据目录 logs\perf-*.jsonl;流畅时日志几乎不增长
	DisablePerfLog bool `json:"disablePerfLog"`
	/* ---- agent 能力(对话自身即 agent,无独立 agent 定义) ---- */
	PermissionMode  string            `json:"permissionMode"`  // 工具权限模式:"auto" | "ask" | "yolo"
	ToolPermissions map[string]string `json:"toolPermissions"` // 单工具权限覆盖:工具名 → "auto" | "ask"(仅写工具生效)
	DisabledTools   []string          `json:"disabledTools"`   // 禁用的工具名列表(内置名或 mcp__server__tool 全名)
	OCREnabled      bool              `json:"ocrEnabled"`      // 是否启用内置 OCR 工具(默认关闭;启用需下载推理引擎与模型,软件默认不打包)
	// 同一主对话允许的协同 agent 数上限(0 = 关闭协同 agent 派单;默认 5)。
	// 只限制「未销毁且未完成」的 agent;超出时 agent_spawn 报错并带回该上限。
	CollabMaxAgents int `json:"collabMaxAgents"`
	// 协同 agent 专用模型(候选集限定为 Models)。空 = 跟随主对话当前模型。
	CollabModel string `json:"collabModel"`
	// 协同 agent 专用思考强度(与前端 ThinkingLevel 一致)。空 = 跟随主对话当前思考强度。
	// 与 CollabModel 相互独立:只设思考强度时模型仍跟随主对话(反之亦然)。
	CollabThinking string            `json:"collabThinking"`
	DisabledSkills []string          `json:"disabledSkills"` // 停用的技能名列表(不进 system prompt 索引、use_skill 拒绝加载;技能列表照常显示)
	MCPServers     []MCPServerConfig `json:"mcpServers"`     // MCP server 列表
	SkillDirs      []string          `json:"skillDirs"`      // skill 目录列表(扫描 */SKILL.md)
	/* ---- 内置 MCP:DeepSeek 网页搜索(按次计费,可关闭) ---- */
	SearchBaseURL        string `json:"searchBaseURL"`        // 搜索服务地址(空 = 官方默认)
	SearchAPIKey         string `json:"searchAPIKey"`         // 搜索密钥(DPAPI 加密落盘,可与对话密钥不同)
	DisableBuiltinSearch bool   `json:"disableBuiltinSearch"` // 关闭内置「DeepSeek 网页搜索」

	/* ---- 内置 MCP:AI 绘图(OpenAI 兼容 images 接口,填了密钥才接入) ---- */
	DrawBaseURL string `json:"drawBaseURL"` // 绘图服务地址(空 = 默认网关 https://console-wiregpt.originraft.com)
	DrawAPIKey  string `json:"drawAPIKey"`  // 绘图密钥(DPAPI 加密落盘,独立于对话/搜索密钥;空 = 不启用绘图工具)

	// 自动批准模式:开启后新建的对话默认勾选输入区的「自动批准」(已存在的对话不受影响)
	AutoApproveDefault bool `json:"autoApproveDefault"`

	// 保留空分组:开启后,分组模式下某项目组的最后一个对话被删除时该组不消失,
	// 留成一个「空分组」占位(前端 uistate 记下工作区路径),方便直接在该项目下
	// 新建对话;空分组上有「移除分组」按钮可手动移除。关闭时组随最后一个对话消失。
	KeepEmptyGroups bool `json:"keepEmptyGroups"`

	// 平滑流式输出:AI 正文逐字符连续播放(默认开启)。关闭后回到「按整句/短时分批
	// 揭示」的旧节奏——每 300~500ms 跳出一批,长短不一。
	SmoothStream     bool `json:"smoothStream"`
	MobileWebEnabled bool `json:"mobileWebEnabled"`
	// MobileWebToken 手机访问口令:开启时随机生成,关闭时清空;没关过就重启程序则沿用
	MobileWebToken string `json:"mobileWebToken"`
	// MobileWebPort 上次监听的端口:重启后优先复用,让手机上的链接保持不变
	MobileWebPort int `json:"mobileWebPort"`
}

// ModelContext 单模型的上下文上限(0 表示未设置:输入回退内置模型上下文表,
// 输出未设置时请求不注入 max_tokens,由模型自行决定输出长度)。
type ModelContext struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

const settingsFile = "settings.json"

// settingsDir 返回设置与数据所在的应用目录(%AppData%\Felix)
func settingsDir() (string, error) {
	return appDir()
}

func defaultSettings() Settings {
	return Settings{
		APIServer:      defaultAPIServer,
		Theme:          "dark",
		StartMode:      "new", // 默认打开新对话(旧配置缺该字段时也走这里)
		UIFontSize:     14,
		BubbleFontSize: 15,
		Language:       "中文",
		SendShortcut:   "enter",
		HistoryLimit:   0, // 默认不限制历史保留
		SettingsShortcut: &ShortcutConfig{
			Ctrl: true, Alt: true, Shift: false, Meta: false, Code: "KeyK",
		},
		DefaultThinking: "medium",
		CompactThinking: "off",
		// 上下文上限按模型设置(空 = 输入回退内置模型上下文表);压缩阈值默认 70%
		ModelContexts:     map[string]ModelContext{},
		CompressThreshold: 70,
		LoopLevel:         "fast",
		LoopRounds:        1,
		NotifyVolume:      100,
		Models:            []string{},
		VisionModels:      []string{},
		CodeCollapsed:     true,
		PermissionMode:    "auto", // 默认工具自动执行(仅限工作区内写入)
		ToolPermissions:   map[string]string{},
		DisabledTools:     []string{},
		OCREnabled:        false, // OCR 默认关闭,且需另行下载引擎与模型
		CollabMaxAgents:   collabDefaultMaxAgents,
		DisabledSkills:    []string{},
		MCPServers:        []MCPServerConfig{},
		SkillDirs:         []string{},
		SmoothStream:      true, // 正文逐字符连续播放(旧配置缺该字段时也走这里)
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
	// 协同 agent 数上限:0 = 关闭(合法);负数视为脏数据回退默认 5。
	// 旧配置缺该字段时由 loadSettingsFromDir「先拷 defaults 再 unmarshal」保留默认 5。
	if cfg.CollabMaxAgents < 0 {
		cfg.CollabMaxAgents = collabDefaultMaxAgents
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
	// 启动模式:仅接受 new/last,其余(含旧配置缺字段的零值)回退 new
	switch cfg.StartMode {
	case "last":
	default:
		cfg.StartMode = "new"
	}
	// 回复语言:空值/空白回退默认中文
	if strings.TrimSpace(cfg.Language) == "" {
		cfg.Language = "中文"
	}
	if cfg.SettingsShortcut == nil || strings.TrimSpace(cfg.SettingsShortcut.Code) == "" {
		cfg.SettingsShortcut = &ShortcutConfig{Ctrl: true, Alt: true, Code: "KeyK"}
	}
	// 默认思考强度:仅接受 off/low/medium/high/xhigh/max,其余(含旧 bool 值残留)回退 medium
	switch cfg.DefaultThinking {
	case "off", "low", "medium", "high", "xhigh", "max":
	default:
		cfg.DefaultThinking = "medium"
	}
	// 协同 agent 思考强度:空 = 跟随主对话(合法);只接受上面的档位,脏值同样回退跟随
	switch cfg.CollabThinking {
	case "", "off", "low", "medium", "high", "xhigh", "max":
	default:
		cfg.CollabThinking = ""
	}
	if cfg.CompressThreshold < 0 || cfg.CompressThreshold > 100 {
		cfg.CompressThreshold = 70
	}
	// Loop 档位是固定协议:旧版本的 5/12/30 轮配置只用于一次性迁移。
	// 旧 settings.json 在 defaults 合并后会带上 fast，因此即使 loopLevel 缺失也要看旧轮次。
	if cfg.LoopLevel == "fast" && (cfg.LoopRounds == 12 || cfg.LoopRounds == 30) {
		cfg.LoopLevel = ""
	}
	switch cfg.LoopLevel {
	case "fast", "standard", "strict":
	default:
		switch cfg.LoopRounds {
		case 12:
			cfg.LoopLevel = "standard"
		case 30:
			cfg.LoopLevel = "strict"
		default:
			cfg.LoopLevel = "fast"
		}
	}
	cfg.LoopRounds = loopRoundsForLevel(cfg.LoopLevel)
	// 提示音响度:20~150 之间有效;0(旧配置缺字段)与越界值回退标准音量 100
	if cfg.NotifyVolume < 20 || cfg.NotifyVolume > 150 {
		cfg.NotifyVolume = 100
	}
	normalizeModelContexts(cfg)
}

func loopRoundsForLevel(level string) int {
	switch level {
	case "standard":
		return 2
	case "strict":
		return 5
	default:
		return 1
	}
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

// loadSettingsFromDir 从 dir 读取并解析设置;settings.json 损坏(截断/写坏)时
// 回读 .bak(上一次成功保存的完整版本),绝不静默按默认值返回——否则 API 地址、
// 模型列表、密钥会全部表现为「丢了」。两个文件都不可用时才回退默认设置。
//
// 主文件与 .bak 都遵循「先拷一份 defaults 再 unmarshal」:旧配置里缺字段时
// 保留默认值(如 CompressThreshold 默认 70),
// 而不是让缺失字段变成零值——并非所有字段都有 normalize 兜底。
func loadSettingsFromDir(dir string, defaults Settings) Settings {
	path := filepath.Join(dir, settingsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return defaults // 首次启动(文件还不存在)属正常情况
	}
	cfg := defaults // 缺失字段保留默认值(与旧 loadSettings 的语义一致)
	perr := json.Unmarshal(data, &cfg)
	if perr == nil {
		return cfg
	}
	// settings.json 解析失败:先记日志(不静默),再回读上一版备份
	ctxlog.Emit("", "settings_corrupt", map[string]any{"bytes": len(data), "err": perr.Error()})
	if bakData, berr := os.ReadFile(filepath.Join(dir, settingsBackupFile)); berr == nil {
		bak := defaults // 同样先拷默认值,再让 .bak 覆盖实际存在的字段
		if berr := json.Unmarshal(bakData, &bak); berr == nil {
			log.Printf("settings.json 解析失败(%v),已回读 %s", perr, settingsBackupFile)
			ctxlog.Emit("", "settings_recovered", map[string]any{"from": settingsBackupFile})
			return bak
		}
	}
	log.Printf("settings.json 解析失败(%v),且无可用备份,回退默认设置", perr)
	return defaults
}

type settingsFileSig struct {
	exists bool
	mod    time.Time
	size   int64
}

func settingsSigOf(path string) settingsFileSig {
	st, err := os.Stat(path)
	if err != nil {
		return settingsFileSig{}
	}
	return settingsFileSig{exists: true, mod: st.ModTime(), size: st.Size()}
}

func (s settingsFileSig) equal(o settingsFileSig) bool {
	if s.exists != o.exists {
		return false
	}
	if !s.exists {
		return true
	}
	return s.size == o.size && s.mod.Equal(o.mod)
}

// settingsCache loadSettings 的内存缓存:settings.json / .bak 的 mtime+size 变化即失效。
// 之前每次调用都读盘 + 重新 JSON 解析 + 两次 DPAPI 解密(每轮模型请求会调用多次)。
type settingsCacheEntry struct {
	valid bool
	dir   string
	main  settingsFileSig
	bak   settingsFileSig
	cfg   Settings
}

var (
	settingsCacheMu sync.Mutex
	settingsCache   settingsCacheEntry
)

// cloneSettings 返回 Settings 的深拷贝:缓存对象会被多个调用方共享,切片/Map/指针
// 字段若共用引用,调用方一改就污染缓存。
func cloneSettings(s Settings) Settings {
	c := s
	c.Models = append([]string(nil), s.Models...)
	c.VisionModels = append([]string(nil), s.VisionModels...)
	c.DisabledTools = append([]string(nil), s.DisabledTools...)
	c.DisabledSkills = append([]string(nil), s.DisabledSkills...)
	c.SkillDirs = append([]string(nil), s.SkillDirs...)
	if s.SettingsShortcut != nil {
		sc := *s.SettingsShortcut
		c.SettingsShortcut = &sc
	}
	if s.ModelContexts != nil {
		m := make(map[string]ModelContext, len(s.ModelContexts))
		for k, v := range s.ModelContexts {
			m[k] = v
		}
		c.ModelContexts = m
	}
	if s.ToolPermissions != nil {
		m := make(map[string]string, len(s.ToolPermissions))
		for k, v := range s.ToolPermissions {
			m[k] = v
		}
		c.ToolPermissions = m
	}
	if s.MCPServers != nil {
		servers := make([]MCPServerConfig, len(s.MCPServers))
		for i, sv := range s.MCPServers {
			servers[i] = sv
			servers[i].Args = append([]string(nil), sv.Args...)
			if sv.Env != nil {
				m := make(map[string]string, len(sv.Env))
				for k, v := range sv.Env {
					m[k] = v
				}
				servers[i].Env = m
			}
			if sv.Headers != nil {
				m := make(map[string]string, len(sv.Headers))
				for k, v := range sv.Headers {
					m[k] = v
				}
				servers[i].Headers = m
			}
		}
		c.MCPServers = servers
	}
	return c
}

// invalidateSettingsCache 在写入设置后调用,确保下一次读取拿到最新值。
func invalidateSettingsCache() {
	settingsCacheMu.Lock()
	settingsCache = settingsCacheEntry{}
	settingsCacheMu.Unlock()
}

func (a *App) loadSettings() Settings {
	dir, derr := settingsDir()
	if derr == nil {
		mainSig := settingsSigOf(filepath.Join(dir, settingsFile))
		bakSig := settingsSigOf(filepath.Join(dir, settingsBackupFile))
		settingsCacheMu.Lock()
		if settingsCache.valid && settingsCache.dir == dir &&
			settingsCache.main.equal(mainSig) && settingsCache.bak.equal(bakSig) {
			cfg := cloneSettings(settingsCache.cfg)
			settingsCacheMu.Unlock()
			return cfg
		}
		settingsCacheMu.Unlock()
		cfg := computeSettingsFromDir(dir)
		settingsCacheMu.Lock()
		settingsCache = settingsCacheEntry{valid: true, dir: dir, main: mainSig, bak: bakSig, cfg: cloneSettings(cfg)}
		settingsCacheMu.Unlock()
		return cfg
	}
	return computeSettingsFromDir("")
}

// computeSettingsFromDir 真正读盘 + 解密 + 归一化(缓存未命中时走这里)。
// dir 为空表示拿不到应用数据目录,直接按默认设置处理。
func computeSettingsFromDir(dir string) Settings {
	cfg := defaultSettings()
	if dir != "" {
		cfg = loadSettingsFromDir(dir, cfg)
	}
	// 密钥:DPAPI 密文解密供内存使用(解密失败说明密文损坏/跨用户读取,置空密钥,
	// 避免拿密文当密钥调 LLM;密文由 SaveConfig 加密落盘,loadSettings 不做迁移)
	cfg.APIKey = decodeSecret(cfg.APIKey)
	cfg.SearchAPIKey = decodeSecret(cfg.SearchAPIKey)
	cfg.DrawAPIKey = decodeSecret(cfg.DrawAPIKey)
	cfg.Models = normalizeModels(cfg.Models)
	if len(cfg.Models) == 0 {
		cfg.Models = defaultSettings().Models
	}
	cfg.VisionModels = normalizeVisionModels(cfg.VisionModels, cfg.Models)
	cfg.VisionHelperModel = normalizeVisionHelper(cfg.VisionHelperModel, cfg.VisionModels)
	cfg.CompactModel = normalizeCompactModel(cfg.CompactModel, cfg.Models)
	cfg.LoopModel = normalizeCompactModel(cfg.LoopModel, cfg.Models)
	cfg.CollabModel = normalizeCompactModel(cfg.CollabModel, cfg.Models)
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

// normalizeCompactModel 压缩模型必须落在模型列表内:它要真能被调用,配错的模型名
// 不能静默留在设置里(压缩是「任务不能中断」的必需动作,拿一个不存在的模型去调
// 只会让每次压缩都降级成单次摘要)。窗口是否够大不在这里判——那取决于当前对话
// 模型,由 resolveCompactionModel 在每次压缩时按实际窗口比较后回退。
func normalizeCompactModel(model string, models []string) string {
	model = strings.TrimSpace(model)
	if model == "" || !slices.Contains(models, model) {
		return ""
	}
	return model
}

// GetConfig 返回当前设置(启动时前端调用)
func (a *App) GetConfig() Settings {
	cfg := a.loadSettings()
	if cfg.MobileWebEnabled && cfg.MobileWebToken != "" {
		// 沿用存下的口令与端口:没关过服务就重启程序,手机上的链接照旧可用
		port, err := mobileWeb.start(a, cfg.MobileWebToken, cfg.MobileWebPort)
		if err != nil {
			log.Printf("启动移动端 Web 服务失败: %v", err)
			cfg.MobileWebEnabled = false
		} else if port != cfg.MobileWebPort {
			// 上次的端口被占用了,记下这次的端口,下次重启还能沿用
			cfg.MobileWebPort = port
			if err := a.SaveConfig(cfg); err != nil {
				log.Printf("保存移动端 Web 端口失败: %v", err)
			}
		}
		if err == nil {
			ensureMobileWebFirewall()
		}
	}
	return cfg
}

/* ---------------- 保存设置:防误覆盖 ---------------- */

// settingsBackupFile 保存前留存的上一版设置(误写后可改回原名恢复)
const settingsBackupFile = settingsFile + ".bak"

// readStoredSettingsRaw 读磁盘上的原始设置(不解密密钥、不做规范化),
// 只用于判断「盘上是否已有用户配置」。settings.json 损坏时同样回读 .bak,
// 否则一份坏文件会让空壳覆盖守卫失效。
func readStoredSettingsRaw(dir string) (Settings, bool) {
	for _, name := range []string{settingsFile, settingsBackupFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var cfg Settings
		if err := json.Unmarshal(data, &cfg); err == nil {
			return cfg, true
		}
	}
	return Settings{}, false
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
	cfg.CompactModel = normalizeCompactModel(cfg.CompactModel, cfg.Models)
	cfg.LoopModel = normalizeCompactModel(cfg.LoopModel, cfg.Models)
	cfg.CollabModel = normalizeCompactModel(cfg.CollabModel, cfg.Models)
	if cfg.DefaultModel != "" && !slices.Contains(cfg.Models, cfg.DefaultModel) {
		cfg.DefaultModel = ""
	}
	if cfg.Theme != "light" && cfg.Theme != "dark" {
		cfg.Theme = "dark"
	}
	normalizeDisplaySettings(&cfg)
	normalizeAgentSettings(&cfg)
	// 内容与盘上当前设置完全一致时跳过落盘:设置页输入是防抖保存,仍可能重复提交同一份
	// (重试、多路触发、「取消」后再保存),每次都要 2 次 DPAPI + MarshalIndent +
	// 两份文件 fsync,还会把 .bak 轮转成「上一份相同内容」。
	// 主文件不存在时必须照常写(首次保存要真的把文件建出来);比较不上(内容确有变化、
	// 或归一化口径不同)也同样照常写,所以这条只是省重复 IO,不影响正确性。
	if _, statErr := os.Stat(filepath.Join(dir, settingsFile)); statErr == nil {
		if cur := a.loadSettings(); reflect.DeepEqual(cur, cfg) {
			return nil
		}
	}
	// API 密钥加密落盘:前端拿到的是解密后的明文,写入前转 DPAPI 密文;
	// 已是密文(防御性)则跳过。DPAPI 加密失败时拒绝保存(返回错误),
	// 避免明文密钥落盘(密钥始终以 DPAPI 密文形式写入磁盘)
	for _, p := range []*string{&cfg.APIKey, &cfg.SearchAPIKey, &cfg.DrawAPIKey} {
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
	// 覆写前留存上一版:守卫只是第一道防线,用户改坏配置也能就地回滚。
	// 旧文件本身已损坏(半截 JSON)时不备份,避免把已有的好备份覆盖成坏数据;
	// 两处写盘都走原子写(tmp + fsync + rename),避免截断留下半截 settings.json。
	path := filepath.Join(dir, settingsFile)
	if old, rerr := os.ReadFile(path); rerr == nil && len(old) > 0 && json.Valid(old) {
		_ = atomicWriteFile(filepath.Join(dir, settingsBackupFile), old, 0o644)
	}
	if err := atomicWriteFile(path, data, 0o644); err != nil {
		return err
	}
	invalidateSettingsCache()
	// 落盘成功后再清理:本次保存的模型列表已不含的模型,不能再留在「运行中切换」
	// 记录里(见 pruneConvModels 注释:残留会让工具循环切回已删除的模型)。
	a.pruneConvModels(cfg.Models)
	return nil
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
