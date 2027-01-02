package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

/* ---------------- 思考模式参数 ---------------- */

// 思考强度档位(前端下拉选择):off 关闭 / low / medium / high / xhigh / max。
// 各家开放的档位不一样(OpenAI GPT-6 五档、DeepSeek / Kimi / GLM 三档、
// 小米 MiMo 与旧版 Kimi 只有开关),某个模型能选哪些由 thinkingCapsRules 决定,
// 前端只展示 options 里有的那些。
const (
	ThinkingOff    = "off"
	ThinkingLow    = "low"
	ThinkingMedium = "medium"
	ThinkingHigh   = "high"
	ThinkingXHigh  = "xhigh"
	ThinkingMax    = "max"
)

// thinkingStrengthRules 按模型家族匹配「思考强度 → 请求参数」注入规则。
// 2026-12 逐家核对官方文档(OpenAI / DeepSeek / 阿里百炼 / Kimi / 智谱 / 火山方舟 /
// Google / xAI / 小米 / Anthropic):只登记在售的主流模型。
//   - OpenAI(chat/completions 的 reasoning_effort):
//     GPT-6 Astra / 6.1 Sol / 6.2 Astra / 6.2 Sol / 6.3 Astra:不可关闭(none 会被拒 400),
//     强度 low/medium/high/xhigh/max;GPT-6.1 Terra / 6 Luna / 6 Sol:可用 none 关闭,强度同上;
//     GPT-5.6 / 5.5 / 5.4 / 5.1-codex-max:可用 none,强度到 xhigh;
//     GPT-5.3-codex / 5.2 / 5.1:可用 none,强度到 high;GPT-5 pro:只有 high;
//     初代 GPT-5 / o3 / o4 / codex:不支持 none(不可关闭),强度到 high;
//     max 只有 Responses API 接受(Chat Completions 会 400)→ 这里统一降到 xhigh
//   - DeepSeek V4:thinking.type 开关 + reasoning_effort(low/high/max,无 medium,medium 映射 high)
//   - 通义千问:qwen4-max / qwen4-35b-a3b 是 enable_thinking 开关 + reasoning_effort(low/high/xhigh);
//     qwen3.8 系(除 omni-flash)始终开启思考,reasoning_effort 只接受 low/medium/xhigh;
//     qwen3.8-omni-flash 的 reasoning_effort 可 none 关闭、可到 max;
//     其余 qwen 仍是 enable_thinking 开关 + thinking_budget 预算(两个参数互斥,只用其一)
//   - 小米 MiMo v2.x:thinking.type 开关(官方 chat/completions 示例即
//     {"thinking":{"type":"disabled"}});chat 协议不分推理强度(none 关、其余开)
//   - Kimi K3 / K3.1:始终开启思考,顶层 reasoning_effort(low/high/max,默认 max),
//     传 thinking 字段会报错 → off 时不注入参数;
//     Kimi K2.7 Code:始终开启思考,不支持 reasoning_effort;
//     Kimi K2.6 及更早:thinking.type 开关(无强度档)
//   - 智谱 GLM-5.4 / 5.3 / 5.3-FLASH / 5.3-FLASHX / 5-flash:强制思考,reasoning_effort
//     只接受 low/high/max,传 disabled 会报错 → off 时不注入;
//     GLM-5.2:thinking 开关 + reasoning_effort(六值全收,官方自行映射);
//     其余 GLM 只有 thinking.type 开关
//   - 豆包:thinking.type 开关 + reasoning_effort(Seed 2.2 / evolving 到 max;2.1 / 2.0 到 high)
//   - Google Gemini 3.x / 4:reasoning_effort(low/medium/high),无法真正关闭 → off 只不注入
//     (Gemini 4 Neon/Hydrogen 原生 thinking_level 还有 xhigh,OpenAI 兼容端点没开该档)
//   - xAI Grok:4.7 / 4.6 / 4.20 为 low/medium/high/xhigh(不可关);4.5 到 high;
//     4.3 可 none 关闭且最高 medium;其余 low/medium/high
//   - Anthropic Claude:官方 OpenAI 兼容层会忽略 reasoning_effort → 不下发参数,由服务端默认
//   - 纯推理模型(模型名含 reasoner/thinking):无法关闭/调强度,不注入(见 ThinkingParamFor)
//
// ThinkingOption 思考档位选择器(前端为分段按钮组)里的一项。
// Value 与 ThinkingParamFor 的 level 取值一致;Label 是该档位在此模型下的说法
// (只有开关的模型把强度档折叠成「开启思考」);Short 是按钮上的极短标签
// (按钮组放不下完整标签);Desc 说明这一档实际下发什么(悬浮提示用)。
type ThinkingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Short string `json:"short,omitempty"`
	Desc  string `json:"desc,omitempty"`
}

// 思考模式形态:决定前端思考下拉长什么样
const (
	// CapsModeLevel 可关闭 + 多档强度(reasoning_effort / thinking_budget)
	CapsModeLevel = "level"
	// CapsModeSwitch 只有开/关,无强度档
	CapsModeSwitch = "switch"
	// CapsModeAlways 思考始终开启,只能调强度(无法关闭)
	CapsModeAlways = "always"
	// CapsModeNone 未收录规则:不下发任何思考参数,选择不生效
	CapsModeNone = "none"
)

// ThinkingCaps 一个模型的思考模式能力。前端思考下拉完全由它驱动:
// 「哪些档位可选、每档叫什么、为什么不可关」都只在这里定义一份。
type ThinkingCaps struct {
	Model   string           `json:"model"`
	Mode    string           `json:"mode"`
	Options []ThinkingOption `json:"options"`
	Note    string           `json:"note"`
}

// 通用档位(各家族按能力挑用;每档措辞与下拉标签保持同一套说法)
var (
	optOff     = ThinkingOption{Value: ThinkingOff, Label: "关闭思考", Short: "关", Desc: "下发关闭参数,不产生思考过程"}
	optOffNoop = ThinkingOption{Value: ThinkingOff, Label: "跟随默认", Short: "默认", Desc: "该模型无法关闭思考:此档不下发参数,由服务端默认"}
	optLow     = ThinkingOption{Value: ThinkingLow, Label: "低强度", Short: "低", Desc: "低思考强度:更快更省"}
	optMedium  = ThinkingOption{Value: ThinkingMedium, Label: "中强度", Short: "中"}
	optHigh    = ThinkingOption{Value: ThinkingHigh, Label: "高强度", Short: "高", Desc: "高思考强度:更慢更贵"}
	optXHigh   = ThinkingOption{Value: ThinkingXHigh, Label: "超高强度", Short: "超高", Desc: "超高思考强度:适合深度研究与长时程任务"}
	optMax     = ThinkingOption{Value: ThinkingMax, Label: "最高强度", Short: "最高", Desc: "最高思考强度:模型能给出的极限档,更慢更贵"}
	optOn      = ThinkingOption{Value: ThinkingMedium, Label: "开启思考", Short: "开", Desc: "该模型只有开/关:开启即按最高强度思考"}
	optFixed   = ThinkingOption{Value: ThinkingMedium, Label: "固定开启", Short: "固定", Desc: "纯推理模型:思考始终开启,不能关闭或调强度"}
)

// levels 组装档位列表:off 档(optOff = 能真关闭;optOffNoop = 关不掉,只写作「跟随默认」)在前,
// 后面跟该模型支持的强度档(从低到高)。
func levels(off ThinkingOption, strengths ...ThinkingOption) []ThinkingOption {
	return append([]ThinkingOption{off}, strengths...)
}

// only 只有强度档的模型(思考始终开启,不能关闭)
func only(strengths ...ThinkingOption) []ThinkingOption { return strengths }

// levelsSwitch 只有开/关:强度档折叠为一项「开启思考」
func levelsSwitch() []ThinkingOption { return []ThinkingOption{optOff, optOn} }

// effortRank 思考档位的强弱次序(off 最低):用于把超出模型上限的档位压回上限。
var effortRank = map[string]int{
	ThinkingOff: 0, ThinkingLow: 1, ThinkingMedium: 2, ThinkingHigh: 3, ThinkingXHigh: 4, ThinkingMax: 5,
}

// openAIEffort 生成 OpenAI 风格(reasoning_effort)的注入函数。
// canDisable:该模型是否接受 reasoning_effort=none(不接受时 off 档只能不注入);
// ceiling:该模型在 Chat Completions 下支持的最高强度档(官方只到 xhigh 的型号选 max 时降为 xhigh)。
func openAIEffort(canDisable bool, ceiling string) func(level string) map[string]any {
	return func(level string) map[string]any {
		if level == ThinkingOff {
			if canDisable {
				return map[string]any{"reasoning_effort": "none"}
			}
			return nil
		}
		effort := level
		if effortRank[effort] > effortRank[ceiling] {
			effort = ceiling
		}
		return map[string]any{"reasoning_effort": effort}
	}
}

var thinkingStrengthRules = []struct {
	Keys   []string
	Params func(level string) map[string]any
}{
	// ============ OpenAI ============
	// GPT-6 Astra / 6.1 Sol / 6.2 Astra / 6.2 Sol / 6.3 Astra:none 会被拒 400 → off 不注入
	{Keys: []string{"gpt-6-astra", "gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.3-astra"},
		Params: openAIEffort(false, ThinkingXHigh)},
	// GPT-6.1 Terra / 6 Luna / 6 Sol:支持 none 关闭思考
	{Keys: []string{"gpt-6.1-terra", "gpt-6-luna", "gpt-6-sol"},
		Params: openAIEffort(true, ThinkingXHigh)},
	// 其余 gpt-6 型号:未逐一列出的按不可关闭处理
	{Keys: []string{"gpt-6"}, Params: openAIEffort(false, ThinkingXHigh)},
	// GPT-5.6:支持 none 与 xhigh(max 只有 Responses API 接受)
	{Keys: []string{"gpt-5.6"}, Params: openAIEffort(true, ThinkingXHigh)},
	// GPT-5.5 / 5.4:支持 none 与 xhigh
	{Keys: []string{"gpt-5.5", "gpt-5.4"}, Params: openAIEffort(true, ThinkingXHigh)},
	// gpt-5.1-codex-max:第一个支持 xhigh 的型号
	{Keys: []string{"gpt-5.1-codex-max"}, Params: openAIEffort(true, ThinkingXHigh)},
	// GPT-5.3-codex / 5.2 / 5.1:支持 none,最高 high(minimal 从 5.1 起不再支持)
	{Keys: []string{"gpt-5.3-codex", "gpt-5.2", "gpt-5.1"}, Params: openAIEffort(true, ThinkingHigh)},
	// GPT-5 pro:只支持(且默认)high
	{Keys: []string{"gpt-5-pro"}, Params: openAIEffort(false, ThinkingHigh)},
	// 初代 GPT-5 / o3 / o4 / codex:不支持 none(不可关闭),最高 high
	{Keys: []string{"gpt-5", "o3", "o4", "codex"}, Params: openAIEffort(false, ThinkingHigh)},
	// ============ DeepSeek ============
	// DeepSeek V4:thinking.type 开关 + reasoning_effort(low/high/max;medium/xhigh 按 high 下发)
	{Keys: []string{"deepseek"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		effort := "high"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingMax:
			effort = "max"
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": effort}
	}},
	// ============ 通义千问 ============
	// qwen4-max / qwen4-35b-a3b:enable_thinking 开关 + reasoning_effort(low/high/xhigh)
	{Keys: []string{"qwen4-max", "qwen4-35b-a3b"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"enable_thinking": false}
		}
		effort := "high"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingXHigh, ThinkingMax:
			effort = "xhigh"
		}
		return map[string]any{"enable_thinking": true, "reasoning_effort": effort}
	}},
	// qwen3.8-omni-flash:reasoning_effort 可 none 关闭、可到 max
	{Keys: []string{"qwen3.8-omni"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"reasoning_effort": "none"}
		}
		return map[string]any{"reasoning_effort": level}
	}},
	// qwen3.8 系:始终开启思考,reasoning_effort 只接受 low/medium/xhigh → off 不注入
	{Keys: []string{"qwen3.8"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return nil
		}
		effort := "xhigh"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingMedium:
			effort = "medium"
		}
		return map[string]any{"reasoning_effort": effort}
	}},
	// 其余 qwen(3.x 及更早的混合思考):enable_thinking 开关 + thinking_budget(不能与 effort 同传)
	{Keys: []string{"qwen"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"enable_thinking": false}
		}
		budget := map[string]int{ThinkingLow: 1024, ThinkingMedium: 4096, ThinkingHigh: 8192}
		b := budget[ThinkingMedium]
		if v, ok := budget[level]; ok {
			b = v
		}
		return map[string]any{"enable_thinking": true, "thinking_budget": b}
	}},
	// ============ Kimi ============
	// Kimi K3 / K3.1:始终开启思考,顶层 reasoning_effort(low/high/max),thinking 字段会报错
	{Keys: []string{"kimi-k3.1", "moonshot-k3.1", "kimi-k3", "moonshot-k3"}, Params: func(level string) map[string]any {
		switch level {
		case ThinkingOff:
			return nil
		case ThinkingLow:
			return map[string]any{"reasoning_effort": "low"}
		case ThinkingMax:
			return map[string]any{"reasoning_effort": "max"}
		}
		return map[string]any{"reasoning_effort": "high"}
	}},
	// Kimi K2.7 Code:始终开启思考,不支持 reasoning_effort
	{Keys: []string{"kimi-k2.7", "moonshot-k2.7"}, Params: func(level string) map[string]any { return nil }},
	// Kimi K2.6 及更早:thinking 开关(无强度档)
	{Keys: []string{"kimi", "moonshot"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": false}
		}
		return map[string]any{"thinking": true}
	}},
	// ============ 小米 MiMo ============
	// MiMo v2.x:thinking.type 开关(chat 协议不分推理强度)
	{Keys: []string{"mimo"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}}
	}},
	// ============ 智谱 GLM ============
	// GLM-5.4 / 5.3 / 5.3-FLASH / 5.3-FLASHX / 5-flash:强制思考,reasoning_effort 只接受 low/high/max
	{Keys: []string{"glm-5.4", "glm-5.3", "glm-5-flash"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return nil
		}
		effort := "max"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingHigh:
			effort = "high"
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": effort}
	}},
	// GLM-5.2:thinking 开关 + reasoning_effort(六值全收,官方自行映射 none/minimal→关、low/medium→high、xhigh→max)
	{Keys: []string{"glm-5.2"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": level}
	}},
	// 智谱其余版本:thinking.type 开关(无强度档)
	{Keys: []string{"glm", "chatglm", "zhipu", "bigmodel"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}}
	}},
	// ============ 豆包 ============
	// 豆包 Seed 2.2 / evolving:thinking 开关 + reasoning_effort(low/high/max)
	{Keys: []string{"doubao-seed-2-2", "coze-2-2", "doubao-seed-evolving"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		effort := "high"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingMax:
			effort = "max"
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": effort}
	}},
	// 豆包 Seed 2.1 / 2.0 及更早:thinking 开关 + reasoning_effort(最高 high)
	{Keys: []string{"doubao", "byteplus", "seed"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		effort := "medium"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingHigh, ThinkingXHigh, ThinkingMax:
			effort = "high"
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": effort}
	}},
	// ============ Google Gemini ============
	// Gemini 3.x / 4:reasoning_effort(low/medium/high),无法关闭 → off 只不注入
	{Keys: []string{"gemini"}, Params: openAIEffort(false, ThinkingHigh)},
	// ============ xAI Grok ============
	// Grok 4.7 / 4.6 / 4.20:low/medium/high/xhigh,不能关闭
	{Keys: []string{"grok-4.7", "grok-4.6", "grok-4.20"}, Params: openAIEffort(false, ThinkingXHigh)},
	// Grok 4.5:最高 high
	{Keys: []string{"grok-4.5"}, Params: openAIEffort(false, ThinkingHigh)},
	// Grok 4.3:none 可关闭,最高 medium
	{Keys: []string{"grok-4.3"}, Params: openAIEffort(true, ThinkingMedium)},
	// Grok 其余:low/medium/high
	{Keys: []string{"grok"}, Params: openAIEffort(false, ThinkingHigh)},
	// ============ Anthropic Claude ============
	// 官方 OpenAI 兼容层忽略 reasoning_effort → 不下发,由网关/服务端默认
	{Keys: []string{"claude", "anthropic"}, Params: func(level string) map[string]any {
		return nil
	}},
}

// thinkingCapsRules 各家族的「思考模式能力」:Keys 与 thinkingStrengthRules 逐条一一
// 对应(顺序与写法完全一致)。改一处必须同步另一处,TestThinkingCapsParity 会校验,
// 避免「下拉显示的档位」与「实际下发的参数」两套真相漂移。
var thinkingCapsRules = []struct {
	Keys []string
	Caps ThinkingCaps
}{
	// ============ OpenAI ============
	{Keys: []string{"gpt-6-astra", "gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.3-astra"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh, optXHigh, optMax),
		Note:    "GPT-6 Astra / Sol 系不可关闭思考,推理强度五档:低/中/高/超高/最高(Chat Completions 上限 xhigh,选最高按 xhigh 下发)",
	}},
	{Keys: []string{"gpt-6.1-terra", "gpt-6-luna", "gpt-6-sol"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh, optXHigh, optMax),
		Note:    "GPT-6.1 Terra / 6 Luna / 6 Sol:可用 reasoning_effort=none 关闭思考,强度五档(Chat Completions 上限 xhigh)",
	}},
	{Keys: []string{"gpt-6"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh, optXHigh, optMax),
		Note:    "GPT-6 系列(未逐一列出的型号)按不可关闭处理,推理强度五档",
	}},
	{Keys: []string{"gpt-5.6"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh, optXHigh, optMax),
		Note:    "GPT-5.6:可关闭,强度到超高(max 只有 Responses API 接受,选最高按 xhigh 下发)",
	}},
	{Keys: []string{"gpt-5.5", "gpt-5.4"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh, optXHigh),
		Note:    "GPT-5.5 / 5.4:可关闭,强度低/中/高/超高",
	}},
	{Keys: []string{"gpt-5.1-codex-max"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh, optXHigh),
		Note:    "gpt-5.1-codex-max:可关闭,第一个支持超高强度的型号",
	}},
	{Keys: []string{"gpt-5.3-codex", "gpt-5.2", "gpt-5.1"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh),
		Note:    "GPT-5.1 ~ 5.3:可关闭,强度低/中/高(不支持 xhigh)",
	}},
	{Keys: []string{"gpt-5-pro"}, Caps: ThinkingCaps{
		Mode:    CapsModeAlways,
		Options: only(optHigh),
		Note:    "GPT-5 pro 只支持 high 一档",
	}},
	{Keys: []string{"gpt-5", "o3", "o4", "codex"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh),
		Note:    "初代 GPT-5 / o3 / o4 / codex:不支持 none(关不掉),强度低/中/高",
	}},
	// ============ DeepSeek ============
	{Keys: []string{"deepseek"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optHigh, optMax),
		Note:    "DeepSeek V4:thinking 开关 + reasoning_effort(只有低/高/最高三档,没有中档)",
	}},
	// ============ 通义千问 ============
	{Keys: []string{"qwen4-max", "qwen4-35b-a3b"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optHigh, optXHigh),
		Note:    "Qwen4:enable_thinking 开关 + reasoning_effort(低/高/超高)",
	}},
	{Keys: []string{"qwen3.8-omni"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh, optXHigh, optMax),
		Note:    "Qwen3.8 Omni Flash:可关闭,推理强度五档",
	}},
	{Keys: []string{"qwen3.8"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optXHigh),
		Note:    "Qwen3.8 系始终开启思考,reasoning_effort 只接受低/中/超高(默认超高)",
	}},
	{Keys: []string{"qwen"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh),
		Note:    "通义千问混合思考:开关 + 思考预算(低 1K / 中 4K / 高 8K token)",
	}},
	// ============ Kimi ============
	{Keys: []string{"kimi-k3.1", "moonshot-k3.1", "kimi-k3", "moonshot-k3"}, Caps: ThinkingCaps{
		Mode:    CapsModeAlways,
		Options: only(optLow, optHigh, optMax),
		Note:    "Kimi K3 / K3.1 始终开启思考,只能调强度(低/高/最高,默认最高)",
	}},
	{Keys: []string{"kimi-k2.7", "moonshot-k2.7"}, Caps: ThinkingCaps{
		Mode:    CapsModeAlways,
		Options: []ThinkingOption{optFixed},
		Note:    "Kimi K2.7 Code 始终开启思考,且不支持推理强度档",
	}},
	{Keys: []string{"kimi", "moonshot"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "Kimi 旧版只有思考开关,没有强度档",
	}},
	// ============ 小米 MiMo ============
	{Keys: []string{"mimo"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "小米 MiMo 只有思考开关(thinking.type),现阶段不分推理强度",
	}},
	// ============ 智谱 GLM ============
	{Keys: []string{"glm-5.4", "glm-5.3", "glm-5-flash"}, Caps: ThinkingCaps{
		Mode:    CapsModeAlways,
		Options: only(optLow, optHigh, optMax),
		Note:    "GLM-5.3 及以上强制思考(传 disabled 会报错),只能调强度(低/高/最高,默认最高)",
	}},
	{Keys: []string{"glm-5.2"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh, optXHigh, optMax),
		Note:    "GLM-5.2:thinking 开关 + reasoning_effort(官方自行映射:低/中→高,超高→最高)",
	}},
	{Keys: []string{"glm", "chatglm", "zhipu", "bigmodel"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "智谱 GLM 只有思考开关(thinking.type),没有强度档",
	}},
	// ============ 豆包 ============
	{Keys: []string{"doubao-seed-2-2", "coze-2-2", "doubao-seed-evolving"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optHigh, optMax),
		Note:    "豆包 Seed 2.2 / evolving:thinking 开关 + reasoning_effort(低/高/最高)",
	}},
	{Keys: []string{"doubao", "byteplus", "seed"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium, optHigh),
		Note:    "豆包 Seed 2.x:thinking 开关 + reasoning_effort(低/中/高)",
	}},
	// ============ Google Gemini ============
	{Keys: []string{"gemini"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh),
		Note:    "Gemini 3.x / 4 只能调推理强度(低/中/高,不支持 minimal),关闭档不下发参数",
	}},
	// ============ xAI Grok ============
	{Keys: []string{"grok-4.7", "grok-4.6", "grok-4.20"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh, optXHigh),
		Note:    "Grok 4.6 / 4.7 / 4.20 不能关闭思考,强度低/中/高/超高(默认高)",
	}},
	{Keys: []string{"grok-4.5"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh),
		Note:    "Grok 4.5 不能关闭思考,强度低/中/高",
	}},
	{Keys: []string{"grok-4.3"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOff, optLow, optMedium),
		Note:    "Grok 4.3:none 可关闭思考,强度低/中",
	}},
	{Keys: []string{"grok"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levels(optOffNoop, optLow, optMedium, optHigh),
		Note:    "Grok:只能调推理强度(低/中/高),关闭档不下发参数",
	}},
	// ============ Anthropic Claude ============
	{Keys: []string{"claude", "anthropic"}, Caps: ThinkingCaps{
		Mode:    CapsModeNone,
		Options: levels(optOffNoop, optLow, optMedium, optHigh),
		Note:    "Claude 的 OpenAI 兼容层会忽略 reasoning_effort:选择不生效,由服务端默认",
	}},
}

// ThinkingCapabilities 返回模型对应的思考模式能力(前端思考下拉据此自适应)。
// 纯推理模型(reasoner/thinking)固定开启;未收录的模型给强度档但 off 档写作
// 「跟随默认」并注明「选择不生效」——与 ThinkingParamFor 的实际行为一致(不下发参数)。
func ThinkingCapabilities(model string) ThinkingCaps {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ThinkingCaps{Model: model, Mode: CapsModeNone, Options: levels(optOffNoop, optLow, optMedium, optHigh), Note: "尚未选择模型"}
	}
	if strings.Contains(m, "reasoner") || strings.Contains(m, "thinking") {
		return ThinkingCaps{
			Model:   model,
			Mode:    CapsModeAlways,
			Options: []ThinkingOption{optFixed},
			Note:    "纯推理模型:思考始终开启,不能关闭或调强度",
		}
	}
	for _, rule := range thinkingCapsRules {
		for _, k := range rule.Keys {
			if strings.Contains(m, k) {
				caps := rule.Caps
				caps.Model = model
				return caps
			}
		}
	}
	return ThinkingCaps{
		Model:   model,
		Mode:    CapsModeNone,
		Options: levels(optOffNoop, optLow, optMedium, optHigh),
		Note:    "未收录该模型的思考参数:选择不生效,由服务端默认",
	}
}

// ThinkingParamFor 按模型名与思考强度返回注入参数;纯推理模型
// (模型名含 reasoner/thinking,如各家的 "-thinking" 型号)无法关闭/调强度,
// 返回 nil 不注入。未匹配任何规则家族(含 Anthropic Claude、自定义网关直通
// 模型)同样不注入,交由服务端默认。
func ThinkingParamFor(model, level string) map[string]any {
	m := strings.ToLower(model)
	if strings.Contains(m, "reasoner") || strings.Contains(m, "thinking") {
		return nil
	}
	for _, rule := range thinkingStrengthRules {
		for _, k := range rule.Keys {
			if strings.Contains(m, k) {
				return rule.Params(level)
			}
		}
	}
	return nil
}

/* ---------------- 流式带工具调用 ---------------- */

// Resp 一次流式模型调用的解析结果。
type Resp struct {
	Content   string     `json:"content"`
	Reasoning string     `json:"reasoning"`
	ToolCalls []ToolCall `json:"toolCalls"`
	Usage     Usage      `json:"usage"`
	// StreamDone 是否收到 SSE 终止标记 [DONE]:连接提前断开但 scanner 无错时
	// 该值为 false,调用方据此判定回复被截断。
	StreamDone bool `json:"streamDone"`
	// FinishReason 最后一个 chunk 携带的 finish_reason(stop/length/tool_calls/…)。
	// 空值表示服务端未给出或流被提前切断。
	FinishReason string `json:"finishReason"`
}

// postStream 发一次流式请求(不含 stream_options 降级重试)。
func postStream(ctx context.Context, client *http.Client, baseURL, apiKey string, payload []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if resp != nil {
		if log, ok := ctx.Value(modelTraceKey{}).(modelTrace); ok {
			log("headers", resp.StatusCode, truncate(resp.Header.Get("X-Request-Id"), 128))
		}
	}
	return resp, err
}

// pickCacheTokens 从各家网关五花八门的 usage 字段里挑出「缓存命中 / 未命中」
// 输入 token 数。优先命中/未命中成对给出的(DeepSeek prompt_cache_*),其次
// 只给命中数的(OpenAI prompt_tokens_details.cached_tokens、顶层 cached_tokens、
// Anthropic 风格 cache_read_input_tokens),未命中数缺失时按
// 输入 token 总数 − 命中数 推算,避免前端缓存命中率因缺一半数据而算不出来。
func pickCacheTokens(prompt, promptHit, promptMiss, cacheHit, cacheMiss, cached, cacheRead int) (int, int) {
	hit, miss := promptHit, promptMiss
	if hit == 0 && miss == 0 {
		hit, miss = cacheHit, cacheMiss
	}
	if hit == 0 {
		for _, cand := range []int{cached, cacheRead} {
			if cand > 0 {
				hit = cand
				break
			}
		}
	}
	if hit < 0 {
		hit = 0
	}
	if miss == 0 {
		if prompt > hit {
			miss = prompt - hit
		} else if hit == 0 {
			miss = prompt // 全未命中:输入全算未命中,避免 0/0 无法计算百分比
		}
	}
	if miss < 0 {
		miss = 0
	}
	return hit, miss
}

// StreamLLM 流式调用(stream:true),通过回调实时推送思考/正文段增量,
// 同时累积解析 tool_calls 增量(按 index 归组拼接 arguments)。
// 段语义:思考段与正文段顺序忠实反映到达顺序;段 id 由本函数生成
// (think-<round>-<n> / text-<round>),回调首个增量即代表段创建。
// 工具名在流中首次出现时即通过 onToolStart 上报。
// idleTimeout 为流式响应空闲超时:从最后一次收到数据开始计时,超过该时长
// 无任何数据到达视为连接卡死,主动断开(替代总时长超时,长思考不断流)。
func StreamLLM(ctx context.Context, client *http.Client, baseURL, apiKey, model, system string,
	messages []map[string]any, tools []map[string]any, thinking string, maxOutput int, round, attempt int,
	idleTimeout time.Duration,
	onThinkDelta func(segId, delta string), onThinkEnd func(segId string),
	onTextDelta func(segId, delta string), onToolStart func(index int, name string),
	onArgDelta func(chars int)) (*Resp, error) {
	return streamLLM(ctx, client, baseURL, apiKey, model, system, messages, tools, thinking, maxOutput,
		round, attempt, idleTimeout, onThinkDelta, onThinkEnd, onTextDelta, onToolStart, onArgDelta, nil)
}

// 对话循环额外订阅文件路径预览；不改变 StreamLLM 的公共回调契约。
func streamLLM(ctx context.Context, client *http.Client, baseURL, apiKey, model, system string,
	messages []map[string]any, tools []map[string]any, thinking string, maxOutput int, round, attempt int,
	idleTimeout time.Duration,
	onThinkDelta func(segId, delta string), onThinkEnd func(segId string),
	onTextDelta func(segId, delta string), onToolStart func(index int, name string),
	onArgDelta func(chars int), onToolPath func(index int, name, path string)) (*Resp, error) {

	body := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if strings.TrimSpace(system) != "" {
		body["messages"] = append([]map[string]any{{"role": "system", "content": system}}, messages...)
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	// 输出上限:用户在「模型列表 → 输出上限」显式设置时才注入 max_tokens,
	// 未设置(0)保持不限制,由模型按内容自行决定输出长度。
	if maxOutput > 0 {
		body["max_tokens"] = maxOutput
	}
	if tp := ThinkingParamFor(model, thinking); tp != nil {
		for k, v := range tp {
			body[k] = v
		}
	}
	/* 流式用量:OpenAI 兼容接口默认不在流里返回 usage,必须显式索取
	 * (DeepSeek / OpenAI / vLLM 等均支持 stream_options.include_usage)。
	 * 不索取时整个用量(输入/输出 token、缓存命中)都拿不到,统计恒为 0。 */
	body["stream_options"] = map[string]any{"include_usage": true}

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	resp, err := postStream(ctx, client, baseURL, apiKey, payload)
	if err != nil {
		return nil, err
	}
	/* 个别网关不认 stream_options 会直接 400:去掉该字段重试一次,
	 * 保证对话本身不受影响(只是没有用量统计)。 */
	if resp.StatusCode == http.StatusBadRequest {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		if !strings.Contains(strings.ToLower(string(data)), "stream_options") {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
		}
		delete(body, "stream_options")
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
		resp, err = postStream(ctx, client, baseURL, apiKey, payload)
		if err != nil {
			return nil, err
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
	}

	/* tool_calls 增量累积:index -> 累积器。
	 * 参数分片用 strings.Builder 追加:直接 `+=` 每次都要「已累积整串 + 本次分片」
	 * 重新分配并复制一遍,单个大参数(write 整文件正文、长 JSON)呈平方级复制。
	 * Builder 是均摊线性的,累积器本身是指针(可原地写),行为与事件序列不变。 */
	type tcAcc struct {
		ID, Name string
		Args     strings.Builder
		preview  pathPreview
	}
	tcMap := map[int]*tcAcc{}

	var fullContent, fullReasoning strings.Builder
	var usage Usage
	// 流完整性:streamDone 收到 [DONE];finishReason 记录最后收到的 finish_reason
	streamDone := false
	finishReason := ""
	// 段状态:当前打开的思考/正文段 id(段序忠实反映到达顺序,思考增量不丢弃)
	thinkSeg := ""
	textSeg := ""
	thinkN := 0
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	// 流空闲超时:从最后一次收到数据开始计时,超过 idleTimeout 无任何数据
	// 即断开;正常长思考(思考 token 持续到达)不受总时长限制。
	var idleTimedOut atomic.Bool
	idleTimer := time.NewTimer(idleTimeout)
	defer idleTimer.Stop()
	idleDone := make(chan struct{})
	defer close(idleDone)
	go func() {
		select {
		case <-idleTimer.C:
			idleTimedOut.Store(true)
			resp.Body.Close() // 中断 scanner.Scan()
		case <-idleDone:
		}
	}()
	feedIdleTimer := func() {
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C: // 已到期:排空
			default:
			}
		}
		idleTimer.Reset(idleTimeout)
	}
	feedIdleTimer()
	// 首个数据帧与首个可用增量分开计时，避免把字段不兼容误判成上游延迟。
	trace, _ := ctx.Value(modelTraceKey{}).(modelTrace)
	seenFrame, seenInvalid := false, false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if trace != nil && !seenFrame && data != "" && data != "[DONE]" {
			trace("first_sse", 0, "")
			seenFrame = true
		}
		if data == "[DONE]" {
			streamDone = true
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens          int `json:"prompt_tokens"`
				CompletionTokens      int `json:"completion_tokens"`
				PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
				PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
				CacheHitTokens        int `json:"cache_hit_tokens"`
				CacheMissTokens       int `json:"cache_miss_tokens"`
				CachedTokens          int `json:"cached_tokens"`
				CacheReadInputTokens  int `json:"cache_read_input_tokens"`
				ReasoningTokens       int `json:"reasoning_tokens"`
				// 部分自建网关(如本项目配套的 LLM 转发网关)会在 usage 里附带
				// 自己的 opencode 计费扩展块,缓存命中数只在这里给出。
				Opencode *struct {
					Tokens *struct {
						CacheRead int `json:"cache_read"`
					} `json:"tokens"`
				} `json:"opencode"`
				PromptTokensDetails *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails *struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			if trace != nil && !seenInvalid {
				trace("sse_decode_error", 0, "")
				seenInvalid = true
			}
			continue
		}
		if chunk.Usage != nil {
			cached := chunk.Usage.CachedTokens
			if cached == 0 && chunk.Usage.PromptTokensDetails != nil {
				cached = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			/* 网关的 opencode 扩展块兜底:上游只把命中数写在这里时,
			 * 前面几处都会是 0,命中率又会变 0%。 */
			if cached == 0 && chunk.Usage.Opencode != nil && chunk.Usage.Opencode.Tokens != nil {
				cached = chunk.Usage.Opencode.Tokens.CacheRead
			}
			hit, miss := pickCacheTokens(chunk.Usage.PromptTokens,
				chunk.Usage.PromptCacheHitTokens, chunk.Usage.PromptCacheMissTokens, chunk.Usage.CacheHitTokens,
				chunk.Usage.CacheMissTokens, cached, chunk.Usage.CacheReadInputTokens)
			reasoning := chunk.Usage.ReasoningTokens
			if reasoning == 0 && chunk.Usage.CompletionTokensDetails != nil {
				reasoning = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
			usage = Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				CacheHitTokens:   hit,
				CacheMissTokens:  miss,
				ReasoningTokens:  reasoning,
			}
		}
		for _, ch := range chunk.Choices {
			d := ch.Delta
			// 心跳、角色占位和空增量不是模型进展。
			if d.Content != "" || d.Reasoning != "" || len(d.ToolCalls) > 0 {
				feedIdleTimer()
			}
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				finishReason = *ch.FinishReason
			}
			if d.Content != "" {
				fullContent.WriteString(d.Content)
				if textSeg == "" {
					// 正文首增量:闭合思考段,创建正文段(思考必在正文前)
					if thinkSeg != "" && onThinkEnd != nil {
						onThinkEnd(thinkSeg)
						thinkSeg = ""
					}
					textSeg = fmt.Sprintf("text-%d", round)
					if attempt > 0 {
						// 重试轮:正文段换新 id,避免与失败尝试的残段混淆
						textSeg = fmt.Sprintf("text-%d-r%d", round, attempt)
					}
				}
				if onTextDelta != nil {
					onTextDelta(textSeg, d.Content)
				}
			}
			if d.Reasoning != "" {
				// 思考增量始终保留:正文未开始时归入当前思考段;正文已开始
				// (异常交错)则新建思考段追加,段序列忠实反映到达顺序,不丢内容
				fullReasoning.WriteString(d.Reasoning)
				if thinkSeg == "" {
					thinkN++
					thinkSeg = fmt.Sprintf("think-%d-%d", round, thinkN)
					if attempt > 0 {
						// 重试时思考段也要换 id,否则新 think_begin 被前端当重复忽略,
						// 第二次尝试的思考会追加进失败尝试的思考段里
						thinkSeg = fmt.Sprintf("think-%d-%d-r%d", round, thinkN, attempt)
					}
				}
				if onThinkDelta != nil {
					onThinkDelta(thinkSeg, d.Reasoning)
				}
			}
			for _, tc := range d.ToolCalls {
				acc := tcMap[tc.Index]
				if acc == nil {
					acc = &tcAcc{}
					tcMap[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Function.Name != "" && acc.Name == "" {
					acc.Name = tc.Function.Name
					if onToolStart != nil {
						onToolStart(tc.Index, acc.Name)
					}
				}
				acc.Args.WriteString(tc.Function.Arguments)
				if onToolPath != nil && (acc.Name == "edit" || acc.Name == "write") {
					if path := acc.preview.scan(acc.Args.String()); path != "" {
						onToolPath(tc.Index, acc.Name, path)
					}
				}
				/* 工具参数增量同样算「模型输出」:前端据它把这段算进速度分子,
				 * 否则模型在写一个大文件的参数时速度读数会一路掉到 0(实测症状是闪烁)。 */
				if onArgDelta != nil && tc.Function.Arguments != "" {
					onArgDelta(utf8.RuneCountInString(tc.Function.Arguments))
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if idleTimedOut.Load() && ctx.Err() == nil {
			return nil, fmt.Errorf("模型响应空闲超时(%.0fs 无数据到达)", idleTimeout.Seconds())
		}
		return nil, err
	}
	// 流结束:若思考段仍开着(本轮只有思考无正文),闭合它
	if thinkSeg != "" && onThinkEnd != nil {
		onThinkEnd(thinkSeg)
	}

	// 按 index 升序还原 tool_calls
	out := &Resp{
		Content:      fullContent.String(),
		Reasoning:    fullReasoning.String(),
		Usage:        usage,
		StreamDone:   streamDone,
		FinishReason: finishReason,
	}
	indexes := make([]int, 0, len(tcMap))
	for idx := range tcMap {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	for _, idx := range indexes {
		acc := tcMap[idx]
		out.ToolCalls = append(out.ToolCalls, ToolCall{
			ID:   acc.ID,
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{acc.Name, acc.Args.String()},
		})
	}
	normalizeToolCallIDs(out.ToolCalls, round)
	return out, nil
}

// syntheticToolCallSeq 给「上游没给 id / 同轮复用同一个 id」的工具调用合成 id 的序号。
// 全局递增:同一会话前面几轮可能已经留下合成的 call_* 历史,只按轮次+下标合成会撞。
var syntheticToolCallSeq atomic.Int64

// normalizeToolCallIDs 补齐本轮 tool_calls 的 id 并去重。
//
// 上游不下发 tool_calls[].id 或同一轮复用同一个 id 时,这个 id 既要作为
// assistant.tool_calls[].id 与 tool.tool_call_id 成对回填给模型(空/重复会被上游
// 拒收,微压缩也靠它把结果占位回对应的调用),又曾被并发预取当作结果索引
// (重复 id 会让两个调用串结果)。规则:首个出现的合法 id 原样保留(不动正常上游),
// 空 id 与后续重复的 id 换成合成的唯一 id。
func normalizeToolCallIDs(calls []ToolCall, round int) {
	if len(calls) == 0 {
		return
	}
	// 先登记上游给的全部非空 id:合成时要避开它们,否则会占掉排在后面的「真 id」。
	reserved := make(map[string]bool, len(calls))
	for _, c := range calls {
		if c.ID != "" {
			reserved[c.ID] = true
		}
	}
	seen := make(map[string]bool, len(calls))
	for i := range calls {
		id := calls[i].ID
		if id != "" && !seen[id] {
			seen[id] = true
			continue
		}
		for {
			id = fmt.Sprintf("call_%d_%d_%d", round, i, syntheticToolCallSeq.Add(1))
			if !reserved[id] && !seen[id] {
				break
			}
		}
		calls[i].ID = id
		seen[id] = true
	}
}

// truncate 截断字符串到 n 个字符(按 rune,避免切断多字节字符)。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
