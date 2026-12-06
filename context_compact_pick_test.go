package main

import "testing"

// TestResolveCompactionModel 压缩模型选择:配置值仅在窗口 ≥ 当前对话模型时生效,
// 否则回退当前模型;当前模型未知时直接用配置值;全空返回空串(调用方据此降级)。
func TestResolveCompactionModel(t *testing.T) {
	cases := []struct {
		name      string
		cfg       Settings
		current   string
		want      string
		wantModel int // 顺带校验 modelCtxLimit 的口径(0 = 不校验)
	}{
		{
			name:    "未配置压缩模型时用当前对话模型",
			cfg:     Settings{CompactModel: ""},
			current: "main-model",
			want:    "main-model",
		},
		{
			name: "压缩模型窗口等于主模型时生效",
			cfg: Settings{CompactModel: "small", ModelContexts: map[string]ModelContext{
				"small":      {Input: 380_000},
				"main-model": {Input: 380_000},
			}},
			current: "main-model",
			want:    "small",
		},
		{
			name:    "压缩模型窗口更大时生效",
			cfg:     Settings{CompactModel: "big", ModelContexts: map[string]ModelContext{"big": {Input: 1_000_000}}},
			current: "glm-5.1",
			want:    "big",
			// glm-5.1 内置表 200K;big 配成 1M → 允许
			wantModel: 200_000,
		},
		{
			name:    "压缩模型窗口小于主模型时回退主模型",
			cfg:     Settings{CompactModel: "small", ModelContexts: map[string]ModelContext{"small": {Input: 64_000}}},
			current: "deepseek-flash",
			want:    "deepseek-flash",
		},
		{
			name:    "当前模型未知时直接用配置值",
			cfg:     Settings{CompactModel: "small"},
			current: "",
			want:    "small",
		},
		{
			name:    "都没配置且当前模型未知时退标题模型",
			cfg:     Settings{TitleModel: "title-m"},
			current: "",
			want:    "title-m",
		},
		{
			name:    "全空返回空串",
			cfg:     Settings{},
			current: "",
			want:    "",
		},
	}
	for _, c := range cases {
		if got := resolveCompactionModel(c.cfg, c.current); got != c.want {
			t.Errorf("%s: resolveCompactionModel = %q, want %q", c.name, got, c.want)
		}
		if c.wantModel > 0 {
			if got := modelCtxLimit(c.cfg, c.current); got != c.wantModel {
				t.Errorf("%s: modelCtxLimit(%q) = %d, want %d", c.name, c.current, got, c.wantModel)
			}
		}
	}
}

// TestModelCtxLimitPrefersSettingsOverride 设置里的按模型配置优先于内置窗口表。
func TestModelCtxLimitPrefersSettingsOverride(t *testing.T) {
	cfg := Settings{ModelContexts: map[string]ModelContext{"deepseek-flash": {Input: 512_000}}}
	if got := modelCtxLimit(cfg, "deepseek-flash"); got != 512_000 {
		t.Errorf("modelCtxLimit = %d, want 512000(设置覆盖优先)", got)
	}
	// 未配置的模型回退内置表
	if got := modelCtxLimit(cfg, "glm-5.1"); got != 200_000 {
		t.Errorf("modelCtxLimit(glm-5.1) = %d, want 200000(内置表)", got)
	}
	// 小于下限的配置值视为未设置(与 ContextOverrides 的 1024 门槛一致)
	cfg2 := Settings{ModelContexts: map[string]ModelContext{"glm-5.1": {Input: 10}}}
	if got := modelCtxLimit(cfg2, "glm-5.1"); got != 200_000 {
		t.Errorf("modelCtxLimit = %d, want 200000(过小的配置值应忽略)", got)
	}
}

// TestNormalizeCompactModel 压缩模型必须落在模型列表内。
func TestNormalizeCompactModel(t *testing.T) {
	models := []string{"a", "b"}
	cases := []struct{ in, want string }{
		{"a", "a"},
		{" a ", "a"},
		{"c", ""}, // 不在列表内
		{"", ""},
	}
	for _, c := range cases {
		if got := normalizeCompactModel(c.in, models); got != c.want {
			t.Errorf("normalizeCompactModel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
