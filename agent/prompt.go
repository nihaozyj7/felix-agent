package agent

import (
	"embed"
	"regexp"
	"strings"
	"text/template"
)

/* ================= 提示词片段:内置默认 + 模板渲染 =================
 *
 * 引擎用到的系统提示词不再硬编码在调用点,而是以「片段」为单位:
 *   - 内置默认为本包 prompts/<片段名>.md(嵌入二进制,随版本更新)
 *   - 宿主经 Config.PromptFunc 注入渲染结果,可优先读取用户覆盖文件
 *   - 模板语法为 text/template(标准库),变量由调用点传入
 *
 * 片段命名用下划线小写(identity / judge / auto_continue),与宿主的
 * %AppData%\Felix\prompts\<片段名>.md 覆盖文件一一对应。
 */

//go:embed prompts/*.md
var promptFS embed.FS

// PromptFunc 渲染一个可编辑的提示词片段:宿主实现「用户覆盖优先 → 模板替换 →
// 失败回落内置默认」,返回最终注入模型的文本。
// key 为片段名(如 identity),def 为引擎内置默认模板(供宿主回落与 UI 展示默认值)。
type PromptFunc func(key, def string, vars map[string]any) string

// 片段名常量(与 prompts/<name>.md 对应)。
const (
	PromptIdentity     = "identity"
	PromptJudge        = "judge"
	PromptAutoContinue = "auto_continue"
)

// PromptDefault 返回引擎内置的默认模板文本;不存在返回空串。
func PromptDefault(key string) string {
	data, err := promptFS.ReadFile("prompts/" + key + ".md")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// promptVarPattern 匹配模板里的变量引用 {{.Name}},用于补齐未提供的变量。
var promptVarPattern = regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_]*)`)

// fillMissingPromptVars 把模板引用了但调用点未提供的变量补成空串。
// text/template 对 map 缺失键(元素类型 any)会打印 <no value>,补齐后
// 用户写错变量名只会得到空内容,不会污染注入给模型的文本。
func fillMissingPromptVars(tpl string, vars map[string]any) map[string]any {
	out := make(map[string]any, len(vars)+8)
	for k, v := range vars {
		out[k] = v
	}
	for _, m := range promptVarPattern.FindAllStringSubmatch(tpl, -1) {
		if _, ok := out[m[1]]; !ok {
			out[m[1]] = ""
		}
	}
	return out
}

// RenderPromptTemplate 用 vars 渲染提示词模板。
// 语法错误或执行失败返回 (空串, false),由调用方回落默认文本,
// 避免用户写坏模板导致对话直接不可用。
func RenderPromptTemplate(tpl string, vars map[string]any) (string, bool) {
	t, err := template.New("prompt").Option("missingkey=zero").Parse(tpl)
	if err != nil {
		return "", false
	}
	var sb strings.Builder
	if err := t.Execute(&sb, fillMissingPromptVars(tpl, vars)); err != nil {
		return "", false
	}
	return strings.TrimSpace(sb.String()), true
}

// prompt 取一个片段的最终文本:优先委托宿主(支持用户覆盖),
// 否则(测试/无宿主)直接渲染内置默认模板。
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
