package agent

import (
	"regexp"
	"strings"
	"sync"
	"text/template"
)

/* ================= 提示词片段:默认来源注入 + 模板渲染 =================
 *
 * 引擎用到的系统提示词不再硬编码在调用点,而是以「片段」为单位:
 *   - 出厂默认由宿主注入(见 PromptDefaultSource):全应用只有一份提示词文件,
 *     引擎包不自带 prompts/ 目录,避免同一段文字维护两处
 *   - 宿主经 Config.PromptFunc 注入渲染结果,可优先读取用户自定义内容
 *   - 模板语法为 text/template(标准库),变量由调用点传入
 *
 * 片段命名用小写(目前只有常驻的 base,以及 meta/compaction/attach_note 等
 * 功能性片段),与宿主提示词文件里的「# [片段名]」一一对应。
 */

// PromptFunc 渲染一个可编辑的提示词片段:宿主实现「用户自定义优先 → 模板替换 →
// 失败回落内置默认」,返回最终注入模型的文本。
// key 为片段名(如 identity),def 为引擎侧已知的内置默认模板(供宿主回落与 UI 展示默认值)。
type PromptFunc func(key, def string, vars map[string]any) string

// PromptDefaultSource 由宿主注入:返回片段的内置默认模板。
// 引擎包里没有提示词文件,把它做成变量是为了「只有一份提示词来源」——
// 宿主在启动时把它的提示词文件接进来,引擎测试可自行注入固定文本。
var PromptDefaultSource func(key string) (string, bool)

// 片段名常量(与宿主提示词文件里的片段名对应)。
const (
	// PromptBase 常驻系统提示词:身份 + 记忆约定 + 工具使用约定 + 探索纪律。
	// 这几段都不分场景、不按条件注入,合在一段里最省事——想加一条长期纪律或
	// 删掉不想要的纪律,改这一处即可,不必知道它们原来各自叫什么名字。
	PromptBase = "base"
)

// PromptDefault 返回引擎侧片段的内置默认模板;未注入来源或片段不存在返回空串。
func PromptDefault(key string) string {
	if PromptDefaultSource == nil {
		return ""
	}
	tpl, _ := PromptDefaultSource(key)
	return strings.TrimSpace(tpl)
}

// promptVarPattern 匹配模板里的变量引用 {{.Name}},用于补齐未提供的变量。
var promptVarPattern = regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_]*)`)

// fillMissingPromptVars 把模板引用了但调用点未提供的变量补成空串。
// text/template 对 map 缺失键(元素类型 any)会打印 <no value>,补齐后
// 用户写错变量名只会得到空内容,不会污染注入给模型的文本。
func fillMissingPromptVars(tpl string, vars map[string]any) map[string]any {
	names := make([]string, 0, 8)
	for _, m := range promptVarPattern.FindAllStringSubmatch(tpl, -1) {
		if len(m) > 1 {
			names = append(names, m[1])
		}
	}
	return fillMissingPromptVarsFrom(names, vars)
}

// fillMissingPromptVarsFrom 按已解析的变量名补齐空串(避免每次重跑正则)。
func fillMissingPromptVarsFrom(names []string, vars map[string]any) map[string]any {
	out := make(map[string]any, len(vars)+len(names))
	for k, v := range vars {
		out[k] = v
	}
	for _, n := range names {
		if _, ok := out[n]; !ok {
			out[n] = ""
		}
	}
	return out
}

// RenderPromptTemplate 用 vars 渲染提示词模板。
// 语法错误或执行失败返回 (空串, false),由调用方回落默认文本,
// 避免用户写坏模板导致对话直接不可用。
// compiledPrompt 解析后的提示词模板与模板里引用到的变量名。
type compiledPrompt struct {
	tpl  *template.Template
	vars []string
}

var (
	promptTplMu      sync.Mutex
	promptTplCache   = map[string]*compiledPrompt{}
	promptTplCacheSz = 256
)

// compilePrompt 按模板原文缓存 text/template 解析结果:提示词渲染在每轮会为每个
// 工具/片段调用多次,之前每次都重新 Parse + 正则找变量,是每轮固定开销的大头。
func compilePrompt(tpl string) (*compiledPrompt, bool) {
	if strings.TrimSpace(tpl) == "" {
		return nil, false
	}
	promptTplMu.Lock()
	if c, ok := promptTplCache[tpl]; ok {
		promptTplMu.Unlock()
		return c, true
	}
	promptTplMu.Unlock()
	t, err := template.New("prompt").Option("missingkey=zero").Parse(tpl)
	if err != nil {
		return nil, false
	}
	matches := promptVarPattern.FindAllStringSubmatch(tpl, -1)
	names := make([]string, 0, len(matches))
	seen := make(map[string]bool, len(matches))
	for _, m := range matches {
		if len(m) > 1 && !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	c := &compiledPrompt{tpl: t, vars: names}
	promptTplMu.Lock()
	if len(promptTplCache) >= promptTplCacheSz {
		promptTplCache = map[string]*compiledPrompt{}
	}
	promptTplCache[tpl] = c
	promptTplMu.Unlock()
	return c, true
}

func RenderPromptTemplate(tpl string, vars map[string]any) (string, bool) {
	c, ok := compilePrompt(tpl)
	if !ok {
		return "", false
	}
	var sb strings.Builder
	if err := c.tpl.Execute(&sb, fillMissingPromptVarsFrom(c.vars, vars)); err != nil {
		return "", false
	}
	return strings.TrimSpace(sb.String()), true
}

// prompt 取一个片段的最终文本:优先委托宿主(支持用户自定义),
// 否则(测试/无宿主)直接渲染注入的内置默认模板。
func (c Config) prompt(key string, vars map[string]any) string {
	def := PromptDefault(key)
	if c.PromptFunc != nil {
		if s := strings.TrimSpace(c.PromptFunc(key, def, vars)); s != "" {
			return s
		}
	}
	if s, ok := RenderPromptTemplate(def, vars); ok && s != "" {
		return s
	}
	return def
}
