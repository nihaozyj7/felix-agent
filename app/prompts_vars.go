package main

/* 本文件 = 提示词片段的模板变量校验。
 *
 * text/template 用 missingkey=zero 渲染:变量名写错不会报错,只会渲染成空内容,
 * 于是用户「保存成功,片段却静默少了一段」。这里在保存/预览时显式比对片段声明的
 * 变量表,把写错的变量名直接报出来。
 */

import (
	"regexp"
	"strings"
)

// promptTplVarPattern 匹配模板里的顶层变量引用 {{.Name}} / {{ .Name }} / {{- .Name }}。
var promptTplVarPattern = regexp.MustCompile(`\{\{-?\s*\.([A-Za-z_][A-Za-z0-9_]*)`)

// promptDeclaredVars 返回片段声明的变量名集合(spec.Vars 的每项形如「Workspace 说明」)。
func promptDeclaredVars(spec promptSpec) map[string]bool {
	out := make(map[string]bool, len(spec.Vars))
	for _, v := range spec.Vars {
		if fields := strings.Fields(v); len(fields) > 0 {
			out[fields[0]] = true
		}
	}
	return out
}

// promptUndeclaredVars 返回模板里引用了但片段未声明的变量名(去重、保持出现顺序)。
func promptUndeclaredVars(tpl string, spec promptSpec) []string {
	declared := promptDeclaredVars(spec)
	seen := make(map[string]bool)
	var out []string
	for _, m := range promptTplVarPattern.FindAllStringSubmatch(tpl, -1) {
		name := m[1]
		if declared[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// promptVarHint 片段可用变量的说明文案(报错提示用)。
func promptVarHint(spec promptSpec) string {
	if len(spec.Vars) == 0 {
		return "本片段不提供模板变量"
	}
	return strings.Join(spec.Vars, ";")
}
