package agent

import "testing"

// TestThinkingCapsParity 能力表(前端下拉)与参数表(实际下发)必须逐条一一对应:
// 两表分开是为了各自可读,但绝不允许漏同步——漏了就会出现「下拉写着可关闭、
// 实际只是不注入」这种骗人的开关。
func TestThinkingCapsParity(t *testing.T) {
	if len(thinkingCapsRules) != len(thinkingStrengthRules) {
		t.Fatalf("能力表 %d 条,参数表 %d 条,必须逐条对应", len(thinkingCapsRules), len(thinkingStrengthRules))
	}
	for i := range thinkingStrengthRules {
		a, b := thinkingStrengthRules[i].Keys, thinkingCapsRules[i].Keys
		if len(a) != len(b) {
			t.Fatalf("第 %d 条规则键数量不一致: %v vs %v", i, a, b)
		}
		for j := range a {
			if a[j] != b[j] {
				t.Fatalf("第 %d 条规则第 %d 个键不一致: %q vs %q", i, j, a[j], b[j])
			}
		}
	}
}

// TestThinkingCapabilities 校验各主流模型的思考开关形态与可选档位。
func TestThinkingCapabilities(t *testing.T) {
	cases := []struct {
		model    string
		mode     string
		values   []string // 期望的可选档位(按展示顺序)
		offLabel string   // 期望的 off 档标签(空 = 该模型没有 off 档)
	}{
		// 可真正关闭
		{model: "gpt-6.1-terra", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}, offLabel: "关闭思考"},
		{model: "deepseek-flash", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingHigh, ThinkingMax}, offLabel: "关闭思考"},
		{model: "qwen3.7-plus", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh}, offLabel: "关闭思考"},
		{model: "qwen4-max", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingHigh, ThinkingXHigh}, offLabel: "关闭思考"},
		{model: "glm-5.2", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}, offLabel: "关闭思考"},
		{model: "doubao-seed-2-1-pro-260915", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh}, offLabel: "关闭思考"},
		{model: "doubao-seed-2-2-turbo-261215", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingHigh, ThinkingMax}, offLabel: "关闭思考"},
		{model: "grok-4.3", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium}, offLabel: "关闭思考"},
		// 无法关闭:off 档退化为「跟随默认」
		{model: "gpt-6-astra", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}, offLabel: "跟随默认"},
		{model: "gpt-6.1-sol", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}, offLabel: "跟随默认"},
		{model: "qwen3.8-max", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingXHigh}, offLabel: "跟随默认"},
		{model: "gemini-4-argon", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh}, offLabel: "跟随默认"},
		{model: "grok-4.7", mode: CapsModeLevel, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh}, offLabel: "跟随默认"},
		// 始终开启,只能调强度
		{model: "kimi-k3.1-pro", mode: CapsModeAlways, values: []string{ThinkingLow, ThinkingHigh, ThinkingMax}},
		{model: "kimi-k3", mode: CapsModeAlways, values: []string{ThinkingLow, ThinkingHigh, ThinkingMax}},
		{model: "glm-5.3", mode: CapsModeAlways, values: []string{ThinkingLow, ThinkingHigh, ThinkingMax}},
		{model: "gpt-5-pro", mode: CapsModeAlways, values: []string{ThinkingHigh}},
		{model: "kimi-k2.7-code", mode: CapsModeAlways, values: []string{ThinkingMedium}},
		{model: "deepseek-reasoner", mode: CapsModeAlways, values: []string{ThinkingMedium}}, // 只有开关,强度档折叠
		{model: "kimi-k2", mode: CapsModeSwitch, values: []string{ThinkingOff, ThinkingMedium}, offLabel: "关闭思考"},
		// 小米 MiMo:只有开关,官方示例即 thinking.type=disabled 关闭
		{model: "mimo-v2.6-pro-ultraspeed", mode: CapsModeSwitch, values: []string{ThinkingOff, ThinkingMedium}, offLabel: "关闭思考"},
		{model: "mimo-v2.6-flash", mode: CapsModeSwitch, values: []string{ThinkingOff, ThinkingMedium}, offLabel: "关闭思考"},
		// 智谱旧版:只有开关
		{model: "glm-4.6", mode: CapsModeSwitch, values: []string{ThinkingOff, ThinkingMedium}, offLabel: "关闭思考"},
		// 未收录:off 档写作「跟随默认」(不承诺关闭),选择不生效但下拉仍可用
		{model: "claude-opus-5-5", mode: CapsModeNone, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh}, offLabel: "跟随默认"},
		{model: "custom-model-x", mode: CapsModeNone, values: []string{ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh}, offLabel: "跟随默认"},
	}
	for _, tc := range cases {
		caps := ThinkingCapabilities(tc.model)
		if caps.Model != tc.model {
			t.Fatalf("%s: Model = %q,期望回显模型名", tc.model, caps.Model)
		}
		if caps.Mode != tc.mode {
			t.Fatalf("%s: Mode = %q, 期望 %q", tc.model, caps.Mode, tc.mode)
		}
		if caps.Note == "" {
			t.Fatalf("%s: Note 不能为空(下拉要有说明)", tc.model)
		}
		if len(caps.Options) != len(tc.values) {
			t.Fatalf("%s: 档位 %d 个,期望 %d 个", tc.model, len(caps.Options), len(tc.values))
		}
		for i, want := range tc.values {
			if caps.Options[i].Value != want {
				t.Fatalf("%s: 第 %d 档 = %q, 期望 %q", tc.model, i, caps.Options[i].Value, want)
			}
			if caps.Options[i].Label == "" {
				t.Fatalf("%s: 第 %d 档缺少标签", tc.model, i)
			}
			// 前端是分段按钮组,每档必须有极短标签(2 字以内),否则按钮挤成一行放不下
			if s := caps.Options[i].Short; s == "" || len([]rune(s)) > 2 {
				t.Fatalf("%s: 第 %d 档短标签 = %q, 需 1~2 个字", tc.model, i, s)
			}
		}
		if tc.offLabel != "" && caps.Options[0].Value == ThinkingOff && caps.Options[0].Label != tc.offLabel {
			t.Fatalf("%s: off 档标签 = %q, 期望 %q", tc.model, caps.Options[0].Label, tc.offLabel)
		}
		// 没有 off 档的模型:不允许出现 off(否则用户以为能关)
		if tc.offLabel == "" {
			for _, opt := range caps.Options {
				if opt.Value == ThinkingOff {
					t.Fatalf("%s: 不可关闭却给了 off 档", tc.model)
				}
			}
		}
	}
}

// TestThinkingCapsMatchesParams 下拉说的与实际下发的一致:
// 标签「关闭思考」的 off 档必须真下发关闭参数,「跟随默认」的 off 档必须不注入参数。
func TestThinkingCapsMatchesParams(t *testing.T) {
	for _, rule := range thinkingCapsRules {
		if len(rule.Caps.Options) == 0 {
			t.Fatalf("%v: 档位不能为空", rule.Keys)
		}
		for _, opt := range rule.Caps.Options {
			switch opt.Value {
			case ThinkingOff, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax:
			default:
				t.Fatalf("%v: 非法档位 %q", rule.Keys, opt.Value)
			}
			if opt.Label == "" {
				t.Fatalf("%v: 档位 %q 缺少标签", rule.Keys, opt.Value)
			}
		}
		if rule.Caps.Mode == CapsModeSwitch && len(rule.Caps.Options) != 2 {
			t.Fatalf("%v: 仅开关的模型应只有关闭/开启两项", rule.Keys)
		}
		model := rule.Keys[0]
		off, hasOff := firstOption(rule.Caps.Options, ThinkingOff)
		if !hasOff {
			continue
		}
		injected := ThinkingParamFor(model+"-probe", ThinkingOff) != nil
		realOff := off.Label == "关闭思考"
		if realOff && !injected {
			t.Fatalf("%s: 下拉写「关闭思考」但 off 档没有下发关闭参数", model)
		}
		if !realOff && injected {
			t.Fatalf("%s: 下拉写「%s」但 off 档仍下发了参数", model, off.Label)
		}
	}
}

// TestMiMoThinkingParam 小米 MiMo 必须能真正关闭思考:官方 chat/completions
// 示例即 {"thinking":{"type":"disabled"}}。曾经整族漏登记,导致下拉第一项
// 显示「跟随默认」且任何档位都不下发参数(用户报的就是这个)。
func TestMiMoThinkingParam(t *testing.T) {
	for _, model := range []string{"mimo-v2.6-pro-ultraspeed", "mimo-v2.6-flash", "mimo-v2.6-pro"} {
		off := ThinkingParamFor(model, ThinkingOff)
		if off == nil {
			t.Fatalf("%s: 关闭档没有下发任何参数", model)
		}
		th, ok := off["thinking"].(map[string]any)
		if !ok || th["type"] != "disabled" {
			t.Fatalf("%s: 关闭档参数 = %v,期望 thinking.type=disabled", model, off)
		}
		on := ThinkingParamFor(model, ThinkingHigh)
		if th, ok := on["thinking"].(map[string]any); !ok || th["type"] != "enabled" {
			t.Fatalf("%s: 开启档参数 = %v,期望 thinking.type=enabled", model, on)
		}
		// MiMo 现阶段不分推理强度:不该凭空下发 reasoning_effort
		if _, has := on["reasoning_effort"]; has {
			t.Fatalf("%s: MiMo 不分强度档,不应下发 reasoning_effort", model)
		}
	}
}

// firstOption 在档位列表里找指定值。
func firstOption(opts []ThinkingOption, value string) (ThinkingOption, bool) {
	for _, opt := range opts {
		if opt.Value == value {
			return opt, true
		}
	}
	return ThinkingOption{}, false
}
