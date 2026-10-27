package agent

import (
	"strings"
	"testing"
)

// 引擎内置提示词片段:全部可读且非空
func TestPromptDefaultPresent(t *testing.T) {
	for _, key := range []string{PromptIdentity, PromptJudge, PromptAutoContinue} {
		if strings.TrimSpace(PromptDefault(key)) == "" {
			t.Errorf("缺少内置默认片段 prompts/%s.md", key)
		}
	}
	if PromptDefault("not_exists") != "" {
		t.Error("不存在的片段应返回空串")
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
}

// Config.prompt:无宿主注入时用内置默认模板渲染
func TestConfigPromptWithoutFunc(t *testing.T) {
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
