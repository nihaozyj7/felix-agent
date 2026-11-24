package main

import (
	"embed"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"felix/agent"
)

/* ================= 可编辑提示词片段(用户覆盖 + 模板替换) =================
 *
 * 背景:系统内置提示词原先硬编码在代码里,生产场景(不同行业/语言/规范)
 * 需要用户自行调整。此处把它统一抽成「片段」:
 *   - 出厂默认:本包 prompts/<片段名>.md,嵌入二进制(//go:embed),随版本更新
 *   - 用户覆盖:%AppData%\Felix\prompts\<片段名>.md,同名即覆盖,删除即还原默认
 *   - 模板语法:text/template(标准库),变量由各调用点提供,见 promptSpecs[].Vars
 *
 * 安全性:覆盖文件解析/渲染失败一律回落出厂默认并记日志——用户写坏一个
 * 模板不应该让整个对话不可用。
 *
 * 缓存提醒:片段内容参与 system prompt 稳定前缀,改动会让供应商侧
 * prompt-cache 对已有多话失效一次(见 memory.go 的缓存说明)。
 */

//go:embed prompts/*.md
var promptAssets embed.FS

// promptDirName 用户覆盖文件目录名(位于 %AppData%\Felix\ 下)
const promptDirName = "prompts"

// promptSpec 一个可编辑提示词片段的元信息(设置面板列表项与文档用)。
type promptSpec struct {
	Key   string   // 片段名:文件名前缀,也是覆盖文件名
	Title string   // 面板显示名
	Desc  string   // 用途说明
	Vars  []string // 模板可用变量(仅文档与面板提示用,不参与校验)
}

// promptSpecs 全部可编辑片段;顺序即面板显示顺序。
// 工具描述(tool.<工具名>)是动态片段,不在此表,见 PromptInfo 的 Kind=tool。
var promptSpecs = []promptSpec{
	{
		Key:   agent.PromptIdentity,
		Title: "主系统提示词",
		Desc:  "每次对话注入的身份与工作区说明(最影响模型行为的片段)",
		Vars:  []string{"Workspace 当前工作区路径", "Language 回复语言"},
	},
	{
		Key:   "memory_convention",
		Title: "记忆约定",
		Desc:  "引导模型用 memory(action=add/remove) 维护 MEMORY.md 的约定",
		Vars:  nil,
	},
	{
		Key:   "tool_guide",
		Title: "工具使用约定",
		Desc:  "工具「怎么用」的策略指引(并行调用、先 grep 再 read、改完就跑检查等);工具描述本身只说明是什么",
		Vars:  []string{"shell 本机 shell 名(即命令工具的名字:pwsh/powershell/cmd/sh)"},
	},
	{
		Key:   "explore_discipline",
		Title: "探索纪律",
		Desc:  "约束模型先 grep/glob 定位、只读命中区间、结论式回复(经 promptlab 实测调优)",
		Vars:  nil,
	},
	{
		Key:   agent.PromptJudge,
		Title: "异常结束判定",
		Desc:  "判断助手回复结尾是否被中断的独立分类提示词",
		Vars:  nil,
	},
	{
		Key:   "auto_continue",
		Title: "中断续跑",
		Desc:  "检测到回复被截断时追加的续跑指令",
		Vars:  []string{"Reason 判定原因(如 回复因长度限制被截断)"},
	},
	{
		Key:   "meta",
		Title: "会话标题与摘要",
		Desc:  "首条消息生成会话标题/一句话摘要的指令",
		Vars:  []string{"Text 用户第一条消息"},
	},
	{
		Key:   "compaction",
		Title: "上下文压缩",
		Desc:  "上下文逼近上限时把旧回合压成摘要的指令",
		Vars:  []string{"Conversation 被压缩的对话片段"},
	},
	{
		Key:   "suggest",
		Title: "后续推荐",
		Desc:  "回复正常结束后预测用户接下来可能发送的几句话(推荐条)",
		Vars:  []string{"UserMessages 最近几次用户提问(每条截前/后 30 字)", "LastReply AI 最后回复的末尾 500 字", "Count 最多推荐条数"},
	},
	{
		Key:   "attach_note",
		Title: "附件清单",
		Desc:  "随消息附带文件/文件夹/图片/视频时,追加在用户原话之后的本地路径清单(不含任何使用指导)",
		Vars:  []string{"Paths 附件本地路径列表(每行一条,文件夹以反斜杠结尾)"},
	},
}

// promptSpecByKey 按片段名查元信息;动态片段(tool.*)返回 (零值, false)。
func promptSpecByKey(key string) (promptSpec, bool) {
	for _, s := range promptSpecs {
		if s.Key == key {
			return s, true
		}
	}
	return promptSpec{}, false
}

// promptKeyPattern 合法片段名:小写字母/数字/下划线,工具描述为 tool.<工具名>。
var promptKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)?$`)

// isValidPromptKey 校验片段名,防止路径穿越(覆盖文件名直接由 key 拼出)。
func isValidPromptKey(key string) bool {
	if len(key) > 64 || !promptKeyPattern.MatchString(key) {
		return false
	}
	return !strings.Contains(key, "..")
}

// builtinPromptDefault 返回片段的出厂默认模板;不存在返回空串。
// 引擎片段(identity / judge / auto_continue)的默认嵌入在 agent 包,这里回落读取。
func builtinPromptDefault(key string) string {
	if data, err := promptAssets.ReadFile(promptDirName + "/" + key + ".md"); err == nil {
		return strings.TrimSpace(string(data))
	}
	return agent.PromptDefault(key)
}

// promptOverrideDir 用户覆盖目录 %AppData%\Felix\prompts(不存在则创建)。
func promptOverrideDir() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, promptDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// readPromptOverride 读用户覆盖内容;不存在或读取失败返回 ("", false)。
func readPromptOverride(key string) (string, bool) {
	if !isValidPromptKey(key) {
		return "", false
	}
	dir, err := promptOverrideDir()
	if err != nil {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(dir, key+".md"))
	if err != nil {
		return "", false
	}
	text := string(data)
	if strings.TrimSpace(text) == "" {
		return "", false // 空文件视为未覆盖,回落默认
	}
	return text, true
}

// renderPrompt 渲染提示词模板;失败返回 ("", false)。
func renderPrompt(tpl string, vars map[string]any) (string, bool) {
	return agent.RenderPromptTemplate(tpl, vars)
}

// promptRender 取片段的最终文本:用户覆盖优先,渲染失败逐级回落。
// def 传调用点自带的内置默认(引擎包片段来自 agent.PromptDefault,
// 宿主包片段来自 builtinPromptDefault)。
func promptRender(key, def string, vars map[string]any) string {
	if override, ok := readPromptOverride(key); ok {
		if text, ok := renderPrompt(override, vars); ok && text != "" {
			return text
		}
		log.Printf("提示词片段 %s 的用户覆盖渲染失败,已回落内置默认", key)
	}
	if text, ok := renderPrompt(def, vars); ok && text != "" {
		return text
	}
	log.Printf("提示词片段 %s 内置默认渲染失败,按原文注入", key)
	return strings.TrimSpace(def)
}

/* ---------------- 工具描述片段(tool.<工具名>) ---------------- */

// toolDescKey 内置工具描述对应的片段名:tool.<工具名>。
func toolDescKey(toolName string) string { return "tool." + toolName }

// toolDescription 返回内置工具当前生效的描述文本:
// 用户在 prompts/tool.<工具名>.md 写的内容整段替换原描述,否则用代码内默认。
// 工具描述不做模板渲染(无变量),避免用户误写 {{ }} 影响 schema。
func toolDescription(t *agent.Tool) string {
	if override, ok := readPromptOverride(toolDescKey(t.Name)); ok {
		return strings.TrimSpace(override)
	}
	return t.Description
}

// promptText 宿主侧便捷入口:渲染出厂默认在 prompts/<key>.md 的片段。
func promptText(key string, vars map[string]any) string {
	return promptRender(key, builtinPromptDefault(key), vars)
}

// agentPromptFunc 提供给引擎的渲染入口(注入 agent.Config.PromptFunc):
// 覆盖优先级与回落策略完全由宿主决定,引擎只拿最终文本。
func agentPromptFunc(key, def string, vars map[string]any) string {
	return promptRender(key, def, vars)
}
