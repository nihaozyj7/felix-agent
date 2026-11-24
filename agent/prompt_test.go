package agent

import (
	"strings"
	"testing"
)

// withPromptSource 注入一次性的内置默认来源。
// 引擎包不自带提示词文件,默认模板由宿主注入(见 PromptDefaultSource)。
func withPromptSource(t *testing.T, m map[string]string) {
	t.Helper()
	old := PromptDefaultSource
	PromptDefaultSource = func(key string) (string, bool) {
		s, ok := m[key]
		return s, ok
	}
	t.Cleanup(func() { PromptDefaultSource = old })
}

// 默认模板来自注入的来源:去掉首尾空白,未知片段返回空串
func TestPromptDefaultFromSource(t *testing.T) {
	withPromptSource(t, map[string]string{
		PromptIdentity: "  身份 {{.Language}}  ",
	})
	if got := PromptDefault(PromptIdentity); got != "身份 {{.Language}}" {
		t.Fatalf("PromptDefault 未取到注入内容: %q", got)
	}
	if got := PromptDefault("not_exists"); got != "" {
		t.Fatalf("不存在的片段应返回空串: %q", got)
	}
}

// 没有注入来源时返回空串(引擎不 panic,由调用点决定如何降级)
func TestPromptDefaultWithoutSource(t *testing.T) {
	old := PromptDefaultSource
	PromptDefaultSource = nil
	t.Cleanup(func() { PromptDefaultSource = old })
	if got := PromptDefault(PromptIdentity); got != "" {
		t.Fatalf("未注入来源时应返回空串: %q", got)
	}
}

// 模板渲染:变量替换、缺失变量为空、语法错误返回 false
func TestRenderPromptTemplate(t *testing.T) {
	got, ok := RenderPromptTemplate("理由:{{.Reason}}", map[string]any{"Reason": "被截断"})
	if !ok || got != "理由:被截断" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	got, ok = RenderPromptTemplate("X[{{.Nope}}]Y", nil)
	if !ok || strings.Contains(got, "<no value>") {
		t.Fatalf("缺失变量不应输出 <no value>: %q ok=%v", got, ok)
	}
	if _, ok := RenderPromptTemplate("坏{{.Reason", nil); ok {
		t.Error("语法错误应返回 false")
	}
	if _, ok := RenderPromptTemplate("   ", nil); ok {
		t.Error("空模板应返回 false")
	}
}

// Config.prompt:无宿主注入 PromptFunc 时用注入的默认模板渲染
func TestConfigPromptWithoutFunc(t *testing.T) {
	withPromptSource(t, map[string]string{
		PromptAutoContinue: "继续({{.Reason}})",
	})
	cfg := Config{}
	got := cfg.prompt(PromptAutoContinue, map[string]any{"Reason": "长度限制"})
	if !strings.Contains(got, "长度限制") {
		t.Fatalf("默认片段未渲染变量: %q", got)
	}
	// 宿主注入优先
	cfg.PromptFunc = func(key, def string, vars map[string]any) string {
		if key == PromptAutoContinue {
			return "自定义续跑"
		}
		return def
	}
	if got := cfg.prompt(PromptAutoContinue, nil); got != "自定义续跑" {
		t.Fatalf("宿主注入未生效: %q", got)
	}
}
