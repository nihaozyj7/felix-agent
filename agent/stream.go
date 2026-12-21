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

// 思考强度档位(前端下拉选择):off 关闭 / low / medium / high
const (
	ThinkingOff    = "off"
	ThinkingLow    = "low"
	ThinkingMedium = "medium"
	ThinkingHigh   = "high"
)

// thinkingStrengthRules 按模型家族匹配「思考强度 → 请求参数」注入规则。
// 只登记当前在售的主流模型(2026-12 逐家核对官方文档):
//   - OpenAI GPT-6 Astra / 6.1 Sol:reasoning_effort(low/medium/high/xhigh/max,
//     无 none → 关闭思考只能不注入);GPT-6 Luna / 6.1 Terra:支持 none 关闭
//   - OpenAI 上一代推理系列 o3/o4/gpt-5/codex:reasoning_effort(none 关闭思考)
//   - DeepSeek V4.1-Flash / V4-Pro:thinking.type 开关 + reasoning_effort 强度
//     (官方取值 low/high/max,无 medium,medium 映射 high;默认开启、默认 effort=high)
//   - 通义千问 qwen 混合思考:enable_thinking 开关 + thinking_budget 思考预算(数字,token)。
//     注意 qwen3.8 起 reasoning_effort 与 thinking_budget 不能同传(同时给会 400),
//     故这里只用 budget,不叠加 effort
//   - 小米 MiMo v2.x:thinking.type 开关(官方 chat/completions 示例即
//     {"thinking":{"type":"disabled"}});现阶段不分推理强度(none 关、其余开)
//   - Kimi K3.1 / K3:始终开启思考,顶层 reasoning_effort(low/high/max),
//     无法关闭;且 K3 系列传 thinking 字段会报错 → off 时不注入参数
//   - Kimi K2.6 / K2.7 及更早:thinking.type 开关(无强度档)
//   - GLM-5.3+ / GLM-5.4 / FLASH:强制思考,传 disabled 会报错 → off 时不注入;
//     GLM-5.2:thinking 开关 + reasoning_effort(该版本才支持强度档)
//   - 豆包 doubao:thinking.type 开关(enabled/disabled/auto,无强度档)
//   - Google Gemini 3.x/4:reasoning_effort(low/medium/high);不支持 minimal,
//     无法真正关闭思考 → off 时只不注入
//   - xAI Grok 4.x:reasoning_effort(低/中/高),Grok 4.5+ 无法关闭 → off 时只不注入
//   - Anthropic Claude:官方无 OpenAI 兼容端点,不注入,交由服务端/网关默认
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
	optHigh    = ThinkingOption{Value: ThinkingHigh, Label: "高强度", Short: "高", Desc: "最高思考强度:更慢更贵"}
	optOn      = ThinkingOption{Value: ThinkingMedium, Label: "开启思考", Short: "开", Desc: "该模型只有开/关:开启即按最高强度思考"}
	optFixed   = ThinkingOption{Value: ThinkingMedium, Label: "固定开启", Short: "固定", Desc: "纯推理模型:思考始终开启,不能关闭或调强度"}
)

// levelsWithOff 全档:可关闭 + 三档强度(关闭是真下发关闭参数)
func levelsWithOff() []ThinkingOption {
	return []ThinkingOption{optOff, optLow, optMedium, optHigh}
}

// levelsNoOff 只能调强度:off 档退化为「跟随默认」(不下发参数)
func levelsNoOff() []ThinkingOption {
	return []ThinkingOption{optOffNoop, optLow, optMedium, optHigh}
}

// levelsSwitch 只有开/关:强度档折叠为一项「开启思考」
func levelsSwitch() []ThinkingOption {
	return []ThinkingOption{optOff, optOn}
}

// levelsStrength 不可关闭且只能调强度(始终开启)
func levelsStrength() []ThinkingOption {
	return []ThinkingOption{optLow, optMedium, optHigh}
}

var thinkingStrengthRules = []struct {
	Keys   []string
	Params func(level string) map[string]any
}{
	// GPT-6 Astra / 6.1 Sol:无 none 档,关闭只能不注入(返回 nil)
	{Keys: []string{"gpt-6-astra", "gpt-6.1-sol"}, Params: func(level string) map[string]any {
		effort := "high"
		switch level {
		case ThinkingOff:
			return nil
		case ThinkingLow:
			effort = "low"
		case ThinkingMedium:
			effort = "medium"
		}
		return map[string]any{"reasoning_effort": effort}
	}},
	// OpenAI 推理系列:reasoning_effort(none 关闭思考)
	{Keys: []string{"gpt-6", "gpt-5", "o3", "o4", "codex"}, Params: func(level string) map[string]any {
		effort := "high"
		switch level {
		case ThinkingOff:
			effort = "none"
		case ThinkingLow:
			effort = "low"
		case ThinkingMedium:
			effort = "medium"
		}
		return map[string]any{"reasoning_effort": effort}
	}},
	// DeepSeek v4:thinking.type + reasoning_effort(medium → high,v4 无 medium 档)
	{Keys: []string{"deepseek"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		effort := "high"
		if level == ThinkingLow {
			effort = "low"
		}
		return map[string]any{
			"thinking":         map[string]any{"type": "enabled"},
			"reasoning_effort": effort,
		}
	}},
	// 通义千问混合思考:enable_thinking + thinking_budget(思考预算,越强预算越高)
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
	// Kimi K3.1:始终开启思考,仅强度可调(low/high/max,无 medium)→ off 不注入
	{Keys: []string{"kimi-k3.1", "moonshot-k3.1"}, Params: func(level string) map[string]any {
		switch level {
		case ThinkingOff:
			return nil
		case ThinkingLow:
			return map[string]any{"reasoning_effort": "low"}
		case ThinkingMedium:
			return map[string]any{"reasoning_effort": "high"}
		}
		return map[string]any{"reasoning_effort": "max"}
	}},
	// Kimi K3:顶层 reasoning_effort(off 无法确认 none 支持,不注入仍由模型决定)
	{Keys: []string{"kimi-k3", "moonshot-k3"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return nil
		}
		effort := "medium"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingHigh:
			effort = "high"
		}
		return map[string]any{"reasoning_effort": effort}
	}},
	// Kimi K2 及旧版:thinking 开关(无强度档)
	{Keys: []string{"kimi", "moonshot"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": false}
		}
		return map[string]any{"thinking": true}
	}},
	// 小米 MiMo v2.x:thinking.type 开关(无强度档;官方现阶段不分推理强度)
	{Keys: []string{"mimo"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}}
	}},
	// GLM-5.2:thinking 开关 + reasoning_effort(仅 5.2 支持强度档)
	{Keys: []string{"glm-5.2"}, Params: func(level string) map[string]any {
		switch level {
		case ThinkingOff:
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		case ThinkingLow, ThinkingMedium:
			return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": "high"}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": "max"}
	}},
	// GLM-5.3+ / 5.4 / FLASHX:强制思考,传 disabled 会报错 → 关闭档不注入
	{Keys: []string{"glm-5.3", "glm-5.4", "glm-5-flash"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return nil
		}
		effort := "max"
		switch level {
		case ThinkingLow:
			effort = "low"
		case ThinkingMedium, ThinkingHigh:
			effort = "high"
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": effort}
	}},
	// GLM / 智谱其余版本:thinking.type 开关(无强度档)
	{Keys: []string{"glm", "chatglm", "zhipu", "bigmodel"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}}
	}},
	// 豆包 doubao:thinking.type 开关(无强度档;auto 档暂不暴露)
	{Keys: []string{"doubao", "byteplus", "seed"}, Params: func(level string) map[string]any {
		if level == ThinkingOff {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}}
	}},
	// Gemini 3.x / 4:reasoning_effort(无 minimal → off 只不注入)
	{Keys: []string{"gemini"}, Params: func(level string) map[string]any {
		switch level {
		case ThinkingOff:
			return nil
		case ThinkingLow:
			return map[string]any{"reasoning_effort": "low"}
		case ThinkingMedium:
			return map[string]any{"reasoning_effort": "medium"}
		}
		return map[string]any{"reasoning_effort": "high"}
	}},
	// Grok 4.x:reasoning_effort(off 关闭不可靠 → 只不注入)
	{Keys: []string{"grok"}, Params: func(level string) map[string]any {
		switch level {
		case ThinkingOff:
			return nil
		case ThinkingLow:
			return map[string]any{"reasoning_effort": "low"}
		case ThinkingMedium:
			return map[string]any{"reasoning_effort": "medium"}
		}
		return map[string]any{"reasoning_effort": "high"}
	}},
	// Anthropic Claude:官方无 OpenAI 兼容端点,不下发思考参数(交由网关默认)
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
	// GPT-6 Astra / 6.1 Sol:不可关闭思考,只能调强度
	{Keys: []string{"gpt-6-astra", "gpt-6.1-sol"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsNoOff(),
		Note:    "GPT-6 Astra / Sol 不可关闭思考,只能调推理强度(关闭档不下发参数,即服务端默认)",
	}},
	// OpenAI 推理系列:effort 可到 none,真关闭
	{Keys: []string{"gpt-6", "gpt-5", "o3", "o4", "codex"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsWithOff(),
		Note:    "OpenAI 推理系列:reasoning_effort 可调到 none 真正关闭思考",
	}},
	// DeepSeek V4:开关 + 强度(无中档,中强度按高强度下发)
	{Keys: []string{"deepseek"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsWithOff(),
		Note:    "DeepSeek V4:thinking 开关 + reasoning_effort 强度(没有中档,中强度按高强度下发)",
	}},
	// 通义千问混合思考:开关 + 思考预算
	{Keys: []string{"qwen"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsWithOff(),
		Note:    "通义千问混合思考:开关 + 思考预算(低 1K / 中 4K / 高 8K token)",
	}},
	// Kimi K3.1:始终开启,只能调强度
	{Keys: []string{"kimi-k3.1", "moonshot-k3.1"}, Caps: ThinkingCaps{
		Mode:    CapsModeAlways,
		Options: levelsStrength(),
		Note:    "Kimi K3.1 始终开启思考,只能调强度(中→high、高→max)",
	}},
	// Kimi K3:只能调强度,关闭不可确认
	{Keys: []string{"kimi-k3", "moonshot-k3"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsNoOff(),
		Note:    "Kimi K3 只能调强度,无法确认可关闭(关闭档不下发参数)",
	}},
	// Kimi K2 及更早:只有开关
	{Keys: []string{"kimi", "moonshot"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "Kimi 旧版只有思考开关,没有强度档",
	}},
	// 小米 MiMo v2.x:只有思考开关(现阶段官方不分推理强度)
	{Keys: []string{"mimo"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "小米 MiMo 只有思考开关(thinking.type),现阶段不分推理强度",
	}},
	// GLM-5.2:开关 + 强度档
	{Keys: []string{"glm-5.2"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsWithOff(),
		Note:    "GLM-5.2:thinking 开关 + reasoning_effort(高/中超档按 high、低按 high 下发)",
	}},
	// GLM-5.3+ / 5.4:强制思考,关闭会报错
	{Keys: []string{"glm-5.3", "glm-5.4", "glm-5-flash"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsNoOff(),
		Note:    "GLM-5.3 及以上版本强制思考(传 disabled 会报错),关闭档不下发参数",
	}},
	// GLM / 智谱其余版本:只有开关
	{Keys: []string{"glm", "chatglm", "zhipu", "bigmodel"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "智谱 GLM 只有思考开关(thinking.type),没有强度档",
	}},
	// 豆包:只有开关
	{Keys: []string{"doubao", "byteplus", "seed"}, Caps: ThinkingCaps{
		Mode:    CapsModeSwitch,
		Options: levelsSwitch(),
		Note:    "豆包只有思考开关(thinking.type),没有强度档",
	}},
	// Gemini 3.x / 4:只能调强度
	{Keys: []string{"gemini"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsNoOff(),
		Note:    "Gemini 3.x / 4 只能调推理强度(不支持 minimal),关闭档不下发参数",
	}},
	// Grok 4.x:只能调强度
	{Keys: []string{"grok"}, Caps: ThinkingCaps{
		Mode:    CapsModeLevel,
		Options: levelsNoOff(),
		Note:    "Grok 4.x 只能调推理强度,关闭不可靠(关闭档不下发参数)",
	}},
	// Claude:不下发思考参数(off 档只能是「跟随默认」,不能承诺关闭)
	{Keys: []string{"claude", "anthropic"}, Caps: ThinkingCaps{
		Mode:    CapsModeNone,
		Options: levelsNoOff(),
		Note:    "Claude 无 OpenAI 兼容的思考参数:选择不生效,由网关/服务端默认",
	}},
}

// ThinkingCapabilities 返回模型对应的思考模式能力(前端思考下拉据此自适应)。
// 纯推理模型(reasoner/thinking)固定开启;未收录的模型给强度档但 off 档写作
// 「跟随默认」并注明「选择不生效」——与 ThinkingParamFor 的实际行为一致(不下发参数)。
func ThinkingCapabilities(model string) ThinkingCaps {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ThinkingCaps{Model: model, Mode: CapsModeNone, Options: levelsNoOff(), Note: "尚未选择模型"}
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
		Options: levelsNoOff(),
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
	return out, nil
}

// truncate 截断字符串到 n 个字符(按 rune,避免切断多字节字符)。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
