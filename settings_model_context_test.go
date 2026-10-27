package main

import "testing"

// TestNormalizeModelContexts 按模型上下文配置的清理规则:
// 只保留 models 中存在的模型;输入 <1024、输出 <1 视为未设置;两项都未设置则整条删除。
func TestNormalizeModelContexts(t *testing.T) {
	cases := []struct {
		name string
		in   map[string]ModelContext
		want map[string]ModelContext
	}{
		{
			name: "保留已设置模型并清理越界值",
			in: map[string]ModelContext{
				"deepseek-chat": {Input: 131072, Output: 8192},
				"gpt-4o":        {Input: 100, Output: 0}, // 输入过小 → 未设置,整条删除
			},
			want: map[string]ModelContext{
				"deepseek-chat": {Input: 131072, Output: 8192},
			},
		},
		{
			name: "不在模型列表中的条目被丢弃",
			in:   map[string]ModelContext{"removed-model": {Input: 200000}},
			want: map[string]ModelContext{},
		},
		{
			name: "只有输出上限也保留",
			in:   map[string]ModelContext{"deepseek-chat": {Output: 4096}},
			want: map[string]ModelContext{"deepseek-chat": {Output: 4096}},
		},
		{
			name: "负数输出归零后整条删除",
			in:   map[string]ModelContext{"deepseek-chat": {Output: -1}},
			want: map[string]ModelContext{},
		},
		{
			name: "空配置得到空表",
			in:   nil,
			want: map[string]ModelContext{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Settings{Models: []string{"deepseek-chat", "gpt-4o"}, ModelContexts: c.in}
			normalizeModelContexts(&cfg)
			if len(cfg.ModelContexts) != len(c.want) {
				t.Fatalf("条目数 = %d, 期望 %d (%v)", len(cfg.ModelContexts), len(c.want), cfg.ModelContexts)
			}
			for name, want := range c.want {
				got, ok := cfg.ModelContexts[name]
				if !ok {
					t.Fatalf("缺少 %q 的配置 (%v)", name, cfg.ModelContexts)
				}
				if got != want {
					t.Fatalf("%q = %+v, 期望 %+v", name, got, want)
				}
			}
		})
	}
}

// TestModelContextsRoundTrip 保存后重新读取:按模型的上下文配置应原样保留(不与模型列表脱节)。
func TestModelContextsRoundTrip(t *testing.T) {
	cfg := Settings{
		Models:        []string{"deepseek-chat", "gpt-4o"},
		ModelContexts: map[string]ModelContext{"deepseek-chat": {Input: 131072, Output: 8192}},
	}
	normalizeModelContexts(&cfg)
	if got := cfg.ModelContexts["deepseek-chat"]; got.Input != 131072 || got.Output != 8192 {
		t.Fatalf("配置被意外修改: %+v", got)
	}
	// 删除模型后再次清理:其上下文配置应同步消失
	cfg.Models = []string{"gpt-4o"}
	normalizeModelContexts(&cfg)
	if _, ok := cfg.ModelContexts["deepseek-chat"]; ok {
		t.Fatalf("已删除模型的上下文配置残留: %v", cfg.ModelContexts)
	}
}
