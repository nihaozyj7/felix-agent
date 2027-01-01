package main

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"felix/agent"
)

/* ================= 提示词编辑 API(设置面板) =================
 *
 * 前端「提示词」分区通过这几个方法完成:列出片段、保存、重置为默认、渲染预览、
 * 导出整份文件。用户自定义内容统一写在 %AppData%\Felix\prompts\default.md
 * (与出厂默认同一格式,只写要改的片段),删掉某段即恢复该段默认。
 */

// PromptInfo 一个可编辑提示词片段(面板列表项 + 编辑内容)。
type PromptInfo struct {
	Key        string   `json:"key"`        // 片段名(文件里的「# [片段名]」)
	Title      string   `json:"title"`      // 显示名
	Desc       string   `json:"desc"`       // 用途说明
	Vars       []string `json:"vars"`       // 模板可用变量说明
	Kind       string   `json:"kind"`       // prompt = 系统提示词片段;tool = 内置工具描述
	Default    string   `json:"default"`    // 出厂默认文本
	Current    string   `json:"current"`    // 当前生效文本(有自定义时为自定义内容)
	Customized bool     `json:"customized"` // 是否已被用户自定义
}

// promptSampleVars 预览用样例变量:让用户在面板里看到模板替换后的效果。
var promptSampleVars = map[string]any{
	"Language":      "中文",
	"Workspace":     `C:\Users\me\project`,
	"Reason":        "回复因长度限制被截断",
	"Text":          "帮我看下这个报错是什么原因",
	"Conversation":  "[用户] 帮我修一下构建脚本\n[助手] 已定位到 package.json 的 build 命令\n[工具结果] ok",
	"Paths":         "- C:\\Users\\me\\project\\a.png\n- C:\\Users\\me\\project\\src\\",
	"UserMessages":  "- 帮我看下这个报错是什么原因\n- 直接把构建脚本改好",
	"LastReply":     "已定位到 package.json 的 build 命令,需要把 vite build 换成 vite build --mode prod。",
	"Count":         3,
	"shell":         shellToolName(),
	"VisionCapable": true,
	"HelperModel":   "vision-helper",
	"MaxImages":     agent.MaxAttachedImages,
	"Segments":      "1. input/a3f9c1d2.md · 用户回合 · 812 行 · ID a3f9c1d2 · 帮我修一下构建脚本\n2. input/7b21ee04.md · 用户回合 · 233 行 · ID 7b21ee04 · 再跑一下测试",
	"Quality":       "保留质量——结论、待办、约束与关键路径都要留住;宁可长一些,也不要丢信息",
	"SegmentNum":    2,
}

// ListPrompts 列出全部可编辑提示词片段(系统提示词 + 内置工具描述)。
func (a *App) ListPrompts() []PromptInfo {
	overrides, err := readPromptOverrideDocs()
	if err != nil {
		// 用户手写的自定义文件格式有误:仍然列出片段(全部显示默认内容),
		// 真正阻止误覆盖的是 SavePrompt/ExportPrompts 里的报错。
		overrides = map[string]string{}
	}
	out := make([]PromptInfo, 0, len(promptSpecs)+len(builtinTools))
	for _, spec := range promptSpecs {
		def := builtinPromptDefault(spec.Key)
		current, customized := def, false
		if tpl, ok := overrides[spec.Key]; ok && strings.TrimSpace(tpl) != "" {
			current, customized = strings.TrimSpace(tpl), true
		}
		out = append(out, PromptInfo{
			Key:        spec.Key,
			Title:      spec.Title,
			Desc:       spec.Desc,
			Vars:       builtinPromptVars(spec.Key),
			Kind:       "prompt",
			Default:    def,
			Current:    current,
			Customized: customized,
		})
	}
	for _, t := range builtinTools {
		key := toolDescKey(t.Name)
		// 面板里展示模板原文(与系统片段一致),渲染效果由「预览」按当前模型能力给出
		def := builtinPromptDefault(key)
		current, customized := def, false
		if tpl, ok := overrides[key]; ok && strings.TrimSpace(tpl) != "" {
			current, customized = strings.TrimSpace(tpl), true
		}
		out = append(out, PromptInfo{
			Key:        key,
			Title:      "工具:" + t.Name,
			Desc:       "内置工具 " + t.Name + " 提供给模型的描述(整段替换,影响模型何时调用它;可用 {{if}} 按模型能力分档)",
			Vars:       builtinPromptVars(key),
			Kind:       "tool",
			Default:    def,
			Current:    current,
			Customized: customized,
		})
	}
	return out
}

// promptToolView 构造提示词面板展示用的工具视图:按设置里的默认模型判断能力
// (与 ToolSchemas 组装真实 schema 时同一套字段),让面板显示当前生效的描述。
func (a *App) promptToolView() agent.ToolView {
	cfg := a.loadSettings()
	return agent.ToolView{
		Model:         cfg.DefaultModel,
		VisionCapable: slices.Contains(cfg.VisionModels, cfg.DefaultModel),
		HelperModel:   normalizeVisionHelper(cfg.VisionHelperModel, cfg.VisionModels),
	}
}

// promptExists 判断片段名是否对应一个可编辑片段(系统提示词或内置工具描述)。
func promptExists(key string) bool {
	if _, ok := promptSpecByKey(key); ok {
		return true
	}
	if key == promptShellKey {
		return findBuiltinTool(shellToolName()) != nil
	}
	name, ok := strings.CutPrefix(key, "tool.")
	if !ok {
		return false
	}
	t := findBuiltinTool(name)
	return t != nil && toolDescKey(name) == key
}

// promptSpecFor 返回片段名对应的元信息,并填上它在提示词文件里声明的变量。
func promptSpecFor(key string) (promptSpec, bool) {
	spec, ok := promptSpecByKey(key)
	if !ok {
		if !promptExists(key) {
			return promptSpec{}, false
		}
		spec = promptSpec{Key: key}
	}
	spec.Vars = builtinPromptVars(key)
	return spec, true
}

// SavePrompt 保存片段的用户自定义内容(写入提示词文件的对应段落)。
func (a *App) SavePrompt(key, text string) error {
	if !isValidPromptKey(key) {
		return fmt.Errorf("片段名不合法: %q", key)
	}
	if !promptExists(key) {
		return fmt.Errorf("未知的提示词片段: %q", key)
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("内容为空,若要恢复默认请点「重置为默认」")
	}
	spec, _ := promptSpecFor(key)
	if _, ok := renderPrompt(text, promptSampleVars); !ok {
		return fmt.Errorf("模板语法有误,请检查 {{ }} 是否成对")
	}
	// 变量名写错时 text/template 只会渲染成空,不会报错,这里显式拦下来
	if unknown := promptUndeclaredVars(text, spec); len(unknown) > 0 {
		return fmt.Errorf("模板引用了未知变量 %s;本片段可用变量:%s",
			strings.Join(unknown, "、"), promptVarHint(spec))
	}
	// 用户手写的文件有格式错误时不要覆盖它——那会把用户已有内容整份冲掉
	overrides, err := readPromptOverrideDocs()
	if err != nil {
		return err
	}
	overrides[key] = strings.TrimSpace(text)
	return writePromptOverrideDocs(overrides)
}

// ResetPrompt 删除片段的自定义内容,恢复出厂默认(未自定义过也算成功)。
func (a *App) ResetPrompt(key string) error {
	if !isValidPromptKey(key) {
		return fmt.Errorf("片段名不合法: %q", key)
	}
	if !promptExists(key) {
		return fmt.Errorf("未知的提示词片段: %q", key)
	}
	overrides, err := readPromptOverrideDocs()
	if err != nil {
		return err
	}
	if _, ok := overrides[key]; !ok {
		return nil
	}
	delete(overrides, key)
	return writePromptOverrideDocs(overrides)
}

// PreviewPrompt 用样例变量渲染一段片段文本(面板实时预览)。
// 渲染失败返回错误(与保存时的校验一致)。
func (a *App) PreviewPrompt(key, text string) (string, error) {
	if !isValidPromptKey(key) || !promptExists(key) {
		return "", fmt.Errorf("未知的提示词片段: %q", key)
	}
	spec, _ := promptSpecFor(key)
	if unknown := promptUndeclaredVars(text, spec); len(unknown) > 0 {
		return "", fmt.Errorf("模板引用了未知变量 %s;本片段可用变量:%s",
			strings.Join(unknown, "、"), promptVarHint(spec))
	}
	vars := promptSampleVars
	if strings.HasPrefix(key, "tool.") {
		vars = toolPromptVars(a.promptToolView()) // 工具描述按当前模型的真实能力预览
	}
	rendered, ok := renderPrompt(text, vars)
	if !ok {
		return "", fmt.Errorf("模板语法有误,请检查 {{ }} 是否成对")
	}
	return rendered, nil
}

// PromptDir 返回提示词文件所在目录(面板展示路径、方便用户直接改文件)。
func (a *App) PromptDir() string {
	dir, err := promptOverrideDir()
	if err != nil {
		return ""
	}
	return dir
}

// ExportPrompts 把当前生效的全部片段(出厂默认 + 用户自定义)写成一份完整文件,
// 返回文件路径。之后用户可以整份编辑这一个文件,而不是在面板里逐段改。
func (a *App) ExportPrompts() (string, error) {
	overrides, err := readPromptOverrideDocs()
	if err != nil {
		return "", err
	}
	docs := make(map[string]string, len(builtinPromptDocs()))
	for key, tpl := range builtinPromptDocs() {
		docs[key] = tpl
	}
	for key, tpl := range overrides {
		docs[key] = strings.TrimSpace(tpl)
	}
	if err := writePromptOverrideDocs(docs); err != nil {
		return "", err
	}
	path, err := promptOverridePath()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	return path, nil
}

// CreateCustomPrompts 首次复制带格式说明的完整模板。已有覆盖文件保留原文和注释。
func (a *App) CreateCustomPrompts() (string, error) {
	path, err := promptOverridePath()
	if err != nil {
		return "", err
	}
	data, err := promptAssets.ReadFile("prompts/default.md")
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if os.IsExist(err) {
		return a.PromptDir(), nil
	}
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return a.PromptDir(), nil
}
