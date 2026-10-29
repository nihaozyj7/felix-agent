package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"felix/agent"
)

/* ================= 提示词片段编辑 API(设置面板) =================
 *
 * 前端「提示词」分区通过这四个方法完成:列出片段、保存覆盖、重置为默认、
 * 渲染预览。覆盖文件写在 %AppData%\Felix\prompts\<片段名>.md,删除即还原。
 */

// PromptInfo 一个可编辑提示词片段(面板列表项 + 编辑内容)。
type PromptInfo struct {
	Key        string   `json:"key"`        // 片段名(也是覆盖文件名)
	Title      string   `json:"title"`      // 显示名
	Desc       string   `json:"desc"`       // 用途说明
	Vars       []string `json:"vars"`       // 模板可用变量说明
	Kind       string   `json:"kind"`       // prompt = 系统提示词片段;tool = 内置工具描述
	Default    string   `json:"default"`    // 出厂默认文本
	Current    string   `json:"current"`    // 当前生效文本(有覆盖时为覆盖内容)
	Customized bool     `json:"customized"` // 是否已有用户覆盖
}

// promptSampleVars 预览用样例变量:让用户在面板里看到模板替换后的效果。
var promptSampleVars = map[string]any{
	"Language":     "中文",
	"Workspace":    `C:\Users\me\project`,
	"Reason":       "回复因长度限制被截断",
	"Text":         "帮我看下这个报错是什么原因",
	"Conversation": "[用户] 帮我修一下构建脚本\n[助手] 已定位到 package.json 的 build 命令\n[工具结果] ok",
	"Images":       `- C:\Users\me\AppData\Local\Temp\felix\c1\a.png`,
	"UserMessages": "- 帮我看下这个报错是什么原因\n- 直接把构建脚本改好",
	"LastReply":    "已定位到 package.json 的 build 命令,需要把 vite build 换成 vite build --mode prod。",
	"Count":        3,
}

// ListPrompts 列出全部可编辑提示词片段(系统提示词 + 内置工具描述)。
func (a *App) ListPrompts() []PromptInfo {
	out := make([]PromptInfo, 0, len(promptSpecs)+len(builtinTools))
	for _, spec := range promptSpecs {
		def := builtinPromptDefault(spec.Key)
		override, customized := readPromptOverride(spec.Key)
		current := def
		if customized {
			current = strings.TrimSpace(override)
		}
		out = append(out, PromptInfo{
			Key:        spec.Key,
			Title:      spec.Title,
			Desc:       spec.Desc,
			Vars:       spec.Vars,
			Kind:       "prompt",
			Default:    def,
			Current:    current,
			Customized: customized,
		})
	}
	view := a.promptToolView()
	for _, t := range builtinTools {
		// 默认文本取「模型实际看到的说明」:带 Dynamic 的工具(view_image)会按当前
		// 默认模型的能力渲染不同文案,直接展示静态 Description 会与生效内容不符。
		def := t.Description
		if t.Dynamic != nil {
			if dynDesc, _ := t.Dynamic(view); dynDesc != "" {
				def = dynDesc
			}
		}
		override, customized := readPromptOverride(toolDescKey(t.Name))
		current := def
		if customized {
			current = strings.TrimSpace(override)
		}
		out = append(out, PromptInfo{
			Key:        toolDescKey(t.Name),
			Title:      "工具:" + t.Name,
			Desc:       "内置工具 " + t.Name + " 提供给模型的描述(整段替换,影响模型何时调用它;默认文本随当前模型能力渲染)",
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
	if name, ok := strings.CutPrefix(key, "tool."); ok {
		return findBuiltinTool(name) != nil
	}
	return false
}

// SavePrompt 保存片段的用户覆盖(写入 %AppData%\Felix\prompts\<key>.md)。
// 提示词片段会校验模板语法;工具描述为纯文本,不做模板处理。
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
	if spec, ok := promptSpecByKey(key); ok {
		if _, ok := renderPrompt(text, promptSampleVars); !ok {
			return fmt.Errorf("模板语法有误,请检查 {{ }} 是否成对")
		}
		// 变量名写错时 text/template 只会渲染成空,不会报错,这里显式拦下来
		if unknown := promptUndeclaredVars(text, spec); len(unknown) > 0 {
			return fmt.Errorf("模板引用了未知变量 %s;本片段可用变量:%s",
				strings.Join(unknown, "、"), promptVarHint(spec))
		}
	}
	dir, err := promptOverrideDir()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, key+".md"), []byte(text), 0o644); err != nil {
		return fmt.Errorf("写入覆盖文件失败: %v", err)
	}
	return nil
}

// ResetPrompt 删除片段的用户覆盖,恢复出厂默认(无覆盖文件也算成功)。
func (a *App) ResetPrompt(key string) error {
	if !isValidPromptKey(key) {
		return fmt.Errorf("片段名不合法: %q", key)
	}
	if !promptExists(key) {
		return fmt.Errorf("未知的提示词片段: %q", key)
	}
	dir, err := promptOverrideDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, key+".md")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除覆盖文件失败: %v", err)
	}
	return nil
}

// PreviewPrompt 用样例变量渲染一段片段文本(面板实时预览)。
// 工具描述为纯文本,原样返回;渲染失败返回错误(与保存时的校验一致)。
func (a *App) PreviewPrompt(key, text string) (string, error) {
	if !isValidPromptKey(key) || !promptExists(key) {
		return "", fmt.Errorf("未知的提示词片段: %q", key)
	}
	if _, isPrompt := promptSpecByKey(key); !isPrompt {
		return strings.TrimSpace(text), nil
	}
	spec, _ := promptSpecByKey(key)
	if unknown := promptUndeclaredVars(text, spec); len(unknown) > 0 {
		return "", fmt.Errorf("模板引用了未知变量 %s;本片段可用变量:%s",
			strings.Join(unknown, "、"), promptVarHint(spec))
	}
	rendered, ok := renderPrompt(text, promptSampleVars)
	if !ok {
		return "", fmt.Errorf("模板语法有误,请检查 {{ }} 是否成对")
	}
	return rendered, nil
}

// PromptDir 返回提示词覆盖目录(面板展示路径、方便用户直接改文件)。
func (a *App) PromptDir() string {
	dir, err := promptOverrideDir()
	if err != nil {
		return ""
	}
	return dir
}
