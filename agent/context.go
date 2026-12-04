package agent

import (
	"encoding/json"
	"strings"
)

/* ---------------- 上下文构建(消息组装 + system prompt) ---------------- */

const (
	// DefaultContextTokens 兜底上下文上限(宿主解析 auto 后传入,此处仅防未传)。
	DefaultContextTokens = 131072
	// SummaryMsgPrefix 摘要消息的 content 前缀:用于识别,摘要块永不被再次压缩。
	// 摘要块以 user 角色注入,其后紧跟一条固定 assistant 确认(见 SummaryAckPrompt):
	// 若只靠 MergeAdjacentUsers 把摘要与本轮请求拼成同一条 user 消息,模型会把
	// 摘要内容当成用户当前的要求来回应。
	SummaryMsgPrefix = "(上下文摘要,由旧对话压缩而来)"
	// SummaryAckPrompt 摘要块之后那条固定 assistant 确认消息的正文。
	//
	// 为什么需要它:摘要块是本轮请求里的一条 user 消息,它后面紧跟的往往就是
	// 「用户此刻真正说的话」。早期实现靠 MergeAdjacentUsers 把两条相邻 user
	// 用 \n\n 拼成一条,结果是模型看到一条以「(上下文摘要…)」开头、空两行后
	// 接着真实指令的消息 —— 历史纪要(含"用户要求 X""下一步计划")与当前指令
	// 处在同一角色同一条消息里,只能靠两行空白区分,模型被摘要末尾的旧状态带偏
	// 是常态;更糟的是这条真实用户消息的正文从此以 SummaryMsgPrefix 开头,
	// 下一次压缩时会被 summaryText 当成摘要正文吸进摘要区(用户原话被改写或丢弃)。
	// 插一条固定文本的 assistant 确认,摘要块与用户消息各归各位,天然
	// user/assistant 交替,也不再需要为兼容性而拼接。
	//
	// 固定文本(不随摘要内容变化)还顺带保住了 prompt cache:它在稳定前缀里。
	SummaryAckPrompt = "已了解以上历史摘要(仅作背景参考),接下来按用户最新的消息继续。"
	// ContinuePrompt 空 prompt 续跑时的兜底提示(历史末尾没有待回应的 user/tool 才用)。
	ContinuePrompt = "请继续。"
)

// SummaryBlock 构造摘要块消息(固定前缀 + 摘要正文)。
// 组装(BuildAgentMessages)与压缩写回(compactMessages)必须都走这里,
// 两处的摘要块文本才会字节一致 —— 摘要块属于请求的稳定前缀,措辞漂移即
// 等于整段历史 cache miss。
func SummaryBlock(summary string) map[string]any {
	return map[string]any{"role": "user", "content": SummaryMsgPrefix + "\n" + strings.TrimSpace(summary)}
}

// SummaryAckMessage 构造摘要块之后的固定 assistant 确认消息(见 SummaryAckPrompt)。
func SummaryAckMessage() map[string]any {
	return map[string]any{"role": "assistant", "content": SummaryAckPrompt}
}

// IsSummaryBlock 判断消息是否为压缩摘要块(user 角色 + 固定前缀)。
func IsSummaryBlock(m map[string]any) bool {
	role, _ := m["role"].(string)
	if role != "user" {
		return false
	}
	c, _ := m["content"].(string)
	return strings.HasPrefix(c, SummaryMsgPrefix)
}

// IsSummaryAck 判断消息是否为摘要块之后的固定确认消息。
// 它在前端历史里没有对应条目(模型可见、界面不展示),计数与压缩都要跳过。
func IsSummaryAck(m map[string]any) bool {
	role, _ := m["role"].(string)
	if role != "assistant" {
		return false
	}
	c, _ := m["content"].(string)
	return c == SummaryAckPrompt
}

// EnsureSummaryAck 保证序列里摘要块后面紧跟那条固定确认消息(缺则插入,幂等)。
//
// 只在摘要块后面紧跟 user 消息时才插:那种情况原本是「两条相邻 user」,靠 ack
// 改成 user/assistant 交替。若后面本来就是 assistant(截断可能切在回合中间,
// 历史的第一个 assistant 直接跟在摘要块后),再插 ack 会造出连续 assistant,
// 属于另一种非法序列;此时已有 assistant 隔开,不需要 ack。
func EnsureSummaryAck(msgs []map[string]any) []map[string]any {
	if len(msgs) == 0 || !IsSummaryBlock(msgs[0]) {
		return msgs
	}
	if len(msgs) < 2 {
		return msgs // 摘要块是最后一条:无需分隔
	}
	if next, _ := msgs[1]["role"].(string); next != "user" {
		return msgs // 已是 assistant(或异常 tool):不插,避免连续 assistant
	}
	out := make([]map[string]any, 0, len(msgs)+1)
	out = append(out, msgs[0], SummaryAckMessage())
	out = append(out, msgs[1:]...)
	return out
}

/* ---------------- 内置模型上下文窗口表 ---------------- */

// modelContextTable 内置模型上下文窗口表:键为模型名关键词(小写、包含即命中),
// 顺序即匹配优先级(更具体的模型名在前),值 = 输入上下文 token 上限。
//
// 单一数据来源约定:这张表与前端 frontend/src/utils/context.ts 的
// MODEL_CONTEXT_TABLE 逐条对应(前端负责展示与 StartStream 请求参数,Go 侧在
// 「运行中切换模型」时按新模型窗口重算预算)。改表必须两处同步,
// agent/context_window_test.go 会直接读前端文件校验一致性。
//
// 只登记当前在售的主流模型;未收录的模型回退 DefaultContextTokens(用户可在
// 设置里按模型单独配置,配置值经 Host.ContextOverrides 优先于本表)。
var modelContextTable = []struct {
	Key   string
	Limit int
}{
	// DeepSeek V4.1-Flash / V4-Pro:1M
	{"deepseek-flash", 1_048_576},
	{"deepseek-v4", 1_048_576},
	// OpenAI GPT-6 家族:1.05M
	{"gpt-6", 1_050_000},
	{"gpt-5", 400_000},
	// Anthropic Claude 5 代:1M
	{"claude-fable-5", 1_000_000},
	{"claude-opus-5", 1_000_000},
	{"claude-sonnet-5", 1_000_000},
	{"claude-haiku-5", 1_000_000},
	// Google Gemini 4 / 3.8:1M
	{"gemini-4", 1_048_576},
	{"gemini-3.8", 1_048_576},
	// 阿里通义千问 Qwen3.7 / 3.8:1M
	{"qwen3.8", 1_048_576},
	{"qwen3.7", 1_048_576},
	// 月之暗面 Kimi K3 / K3.1:1M
	{"kimi-k3", 1_048_576},
	{"moonshot-k3", 1_048_576},
	// 智谱 GLM-5.x:5.3/5.2 为 1M,5.1 及更早为 200K
	{"glm-5.3", 1_048_576},
	{"glm-5.2", 1_048_576},
	{"glm-5.1", 200_000},
	// 字节豆包 Seed 2.x:turbo 版 256K
	{"doubao-seed-2-1-turbo", 262_144},
	{"doubao-seed-2-1", 1_048_576},
	{"doubao-seed-evolving", 1_048_576},
	// xAI Grok 4.x:500K
	{"grok-4", 500_000},
}

// BuiltinContextLimit 按内置表解析模型上下文窗口;未收录返回 0(调用方据此回退默认)。
func BuiltinContextLimit(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return 0
	}
	for _, e := range modelContextTable {
		if strings.Contains(m, e.Key) {
			return e.Limit
		}
	}
	return 0
}

// ResolveContextLimit 带兜底的窗口解析:内置表命中即用,未收录模型回退
// DefaultContextTokens(与前端 resolveContextLimit 的口径一致)。
// 运行中切换模型时用它重算预算,避免把大窗口模型按 128K 撑爆。
func ResolveContextLimit(model string) int {
	if n := BuiltinContextLimit(model); n > 0 {
		return n
	}
	return DefaultContextTokens
}

// ToolCall 模型返回的一个工具调用。
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// BuildAgentSystem 构建 agent 模式 system prompt(稳定前缀,利于缓存)。
// 常驻骨架来自可编辑片段 prompts/default.md 的 base 段(身份 + 记忆约定 +
// 工具使用约定 + 探索纪律,一段话到底),记忆与 skill 索引经 host.SystemContext
// 注入,引擎不感知其实现。
func BuildAgentSystem(cfg Config, ws string, host Host) string {
	lang := strings.TrimSpace(cfg.Language)
	if lang == "" {
		lang = "中文"
	}
	var sb strings.Builder
	sb.WriteString(cfg.prompt(PromptBase, map[string]any{
		"Workspace": ws,
		"Language":  lang,
		"shell":     cfg.ShellName,
	}))
	sb.WriteString("\n\n")
	if extra := host.SystemContext(ws); extra != "" {
		sb.WriteString(extra)
	}
	return strings.TrimSpace(sb.String())
}

// BuildAgentMessages 组装 agent 请求消息序列:
// [摘要块 + 固定 assistant 确认(若有)] + [未覆盖历史(跳过 compactedCount 条)] + [当前 prompt],
// 末尾整体合并相邻 user 消息,保证发给模型的序列 user/assistant 交替。
// 摘要块与用户消息始终是两条独立消息(靠 assistant 确认消息隔开),不再拼接。
func BuildAgentMessages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string) []map[string]any {
	return buildAgentMessages(history, compactedSummary, compactedCount, prompt, nil, nil)
}

// BuildAgentMessagesWithImages 同 BuildAgentMessages,但支持图片:
// 当 visionImages 非空时,最后一条 user 消息的 content 用 OpenAI vision 数组
// (text part + image_url data URI),而不是纯文本。
func BuildAgentMessagesWithImages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string, visionImages []VisionImage) []map[string]any {
	return buildAgentMessages(history, compactedSummary, compactedCount, prompt, visionImages, nil)
}

// BuildAgentMessagesWithMedia 同 BuildAgentMessagesWithImages,额外支持视频:
// 图片走 image_url part,视频走 video_url part(fps / media_resolution 与 MiMo 等
// OpenAI 兼容服务端的视频理解约定一致)。
func BuildAgentMessagesWithMedia(history []ChatMsg, compactedSummary string, compactedCount int, prompt string, visionImages []VisionImage, visionVideos []VisionVideo) []map[string]any {
	return buildAgentMessages(history, compactedSummary, compactedCount, prompt, visionImages, visionVideos)
}

// buildAgentMessages 消息组装共用实现。
func buildAgentMessages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string, visionImages []VisionImage, visionVideos []VisionVideo) []map[string]any {
	if compactedCount > 0 {
		if compactedCount >= len(history) {
			history = nil
		} else {
			history = history[compactedCount:]
		}
	}
	messages := make([]map[string]any, 0, len(history)+4)
	if strings.TrimSpace(compactedSummary) != "" {
		// 只放摘要块;紧随其后的固定 assistant 确认要等历史就位后由
		// EnsureSummaryAck 决定插不插(历史首条是 assistant 时不能插)。
		messages = append(messages, SummaryBlock(compactedSummary))
	}
	for _, m := range history {
		switch m.Role {
		case "tool":
			/* 工具结果消息:必须带 tool_call_id(与所属 assistant 的 tool_calls 配对),
			 * 缺 id 直接跳过——成对关系不成立的序列会被部分 API 拒绝。 */
			if strings.TrimSpace(m.ToolCallID) == "" {
				continue
			}
			content := m.Content
			if strings.TrimSpace(content) == "" {
				content = "(空结果)"
			}
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": m.ToolCallID, "content": content,
			})
		case "assistant":
			/* 带工具调用的 assistant:即使正文为空也必须保留(它承载 tool_calls,
			 * 后面的 tool 消息靠它配对),这是恢复被中断对话的关键 */
			if len(m.ToolCalls) > 0 {
				tcs := make([]ToolCall, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					if tc.Type == "" {
						tc.Type = "function"
					}
					tcs = append(tcs, tc)
				}
				messages = append(messages, map[string]any{
					"role": "assistant", "content": m.Content, "tool_calls": tcs,
				})
				continue
			}
			if strings.TrimSpace(m.Content) == "" {
				continue
			}
			messages = append(messages, map[string]any{"role": "assistant", "content": m.Content})
		case "user":
			if strings.TrimSpace(m.Content) == "" {
				continue
			}
			messages = append(messages, map[string]any{"role": "user", "content": m.Content})
		}
	}
	/* prompt 为空 = 续跑:历史末尾已是 user / tool 消息,直接把这条序列重发给模型
	 * (前端「继续」丢弃失败的那一轮请求、复用之前的工具往返,正是这种用法)。 */
	if strings.TrimSpace(prompt) == "" && len(visionImages) == 0 && len(visionVideos) == 0 {
		if needContinuePrompt(messages) {
			messages = append(messages, map[string]any{"role": "user", "content": ContinuePrompt})
		}
		return EnsureSummaryAck(MergeAdjacentUsers(messages))
	}
	messages = append(messages, userMessageWithMedia(prompt, visionImages, visionVideos))
	return EnsureSummaryAck(MergeAdjacentUsers(messages))
}

// needContinuePrompt 判断空 prompt 的续跑序列是否还缺一条 user 消息:
// 历史为空或末尾是 assistant(没有待回应的 user / tool)时,纯空 prompt
// 无法构成合法请求,补一句兜底提示。
func needContinuePrompt(messages []map[string]any) bool {
	if len(messages) == 0 {
		return true
	}
	last, _ := messages[len(messages)-1]["role"].(string)
	return last != "user" && last != "tool"
}

// userMessageWithMedia 构造带媒体的 user 消息:
// content 为 vision 数组(text part + image_url part + video_url part),
// 三者都没有时退化为纯文本。
func userMessageWithMedia(prompt string, visionImages []VisionImage, visionVideos []VisionVideo) map[string]any {
	if len(visionImages) == 0 && len(visionVideos) == 0 {
		return map[string]any{"role": "user", "content": prompt}
	}
	parts := make([]map[string]any, 0, len(visionImages)+len(visionVideos)+1)
	if strings.TrimSpace(prompt) != "" {
		parts = append(parts, map[string]any{"type": "text", "text": prompt})
	}
	for _, img := range visionImages {
		parts = append(parts, map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": img.DataURI,
			},
		})
	}
	for _, vid := range visionVideos {
		parts = append(parts, videoPart(vid))
	}
	return map[string]any{"role": "user", "content": parts}
}

// videoPartFPS 夹取视频帧率到服务端可接受区间(与设置项 0.1~10 一致)。
// part 里 fps 是标准字段,越界值会被服务端拒绝或产生异常计费,这里统一兜底
// (宿主侧 view_video 已夹一次,引擎侧再夹一次以防其他宿主传入越界值)。
func videoPartFPS(fps float64) float64 {
	if fps < 0.1 {
		return 0.1
	}
	if fps > 10 {
		return 10
	}
	return fps
}

// videoPart 单个视频的 content part(OpenAI 兼容的视频理解扩展):
// {"type":"video_url","video_url":{"url":...},"fps":2,"media_resolution":"default"}。
// fps 与 media_resolution 与 url 同级(MiMo 文档的写法),未设置时省略让服务端取默认。
func videoPart(vid VisionVideo) map[string]any {
	part := map[string]any{
		"type":      "video_url",
		"video_url": map[string]any{"url": vid.DataURI},
	}
	if vid.FPS > 0 {
		part["fps"] = videoPartFPS(vid.FPS)
	}
	if vid.Resolution != "" {
		part["media_resolution"] = vid.Resolution
	}
	return part
}

/* ---------------- 工具附图(view_image / view_video) ---------------- */

// mediaAttachMessage 把工具附带的图片与视频打包成一条 user vision 消息:
// 前置一句说明,随后是各图片的 image_url part 与视频的 video_url part。
func mediaAttachMessage(images []VisionImage, videos []VisionVideo) map[string]any {
	names := make([]string, 0, len(images)+len(videos))
	for _, img := range images {
		names = append(names, img.Name)
	}
	for _, vid := range videos {
		names = append(names, vid.Name)
	}
	text := "以下是本次调用附加的媒体内容(仅本次可见):" + strings.Join(names, "、")
	return userMessageWithMedia(text, images, videos)
}

// visionAttachMessage 只附图片时的便捷包装(保留旧签名给已有调用与测试)。
func visionAttachMessage(images []VisionImage) map[string]any {
	return mediaAttachMessage(images, nil)
}

// mediaPlaceholder 媒体降级后的文本消息:只留一句占位。
// 媒体地址不在这里重复——view_image / view_video 的调用参数(tool_calls 里的 path)
// 本身长期留在上下文中,模型需要再看时照着原参数重调即可,重复列地址纯属浪费。
// 保留一行占位是因为该消息要顶替原有的媒体消息,不能直接留空。
func mediaPlaceholder(images []VisionImage, videos []VisionVideo) map[string]any {
	what := "图片已查看(图片内容不保留在上下文中)"
	switch {
	case len(videos) > 0 && len(images) == 0:
		what = "视频已查看(视频内容不保留在上下文中)"
	case len(videos) > 0:
		what = "图片/视频已查看(媒体内容不保留在上下文中)"
	}
	return map[string]any{"role": "user", "content": "[" + what + "]"}
}

// visionImagePlaceholder 图片降级后的文本消息:只留一句占位。
// 图片地址不在这里重复——view_image 的调用参数(tool_calls 里的 path)本身
// 就长期留在上下文中,模型需要再看时照着原参数重调即可,重复列地址纯属浪费。
// 保留一行占位是因为该消息要顶替原有的 vision 消息,不能直接留空。
func visionImagePlaceholder(images []VisionImage) map[string]any {
	return mediaPlaceholder(images, nil)
}

// maxRequestPayloadBytes 单次请求消息体的体积上限(只用于内联媒体的护栏)。
// 取值低于常见上游/网关的请求体上限(网关 32MB),留出 system prompt 与工具结果的余量。
const maxRequestPayloadBytes = 20 << 20

// PayloadBytes 返回消息序列化后的字节数。
// token 估算对图片按固定值计,看不出 base64 到底占了多大请求体,只能真的序列化一次。
func PayloadBytes(messages []map[string]any) int {
	b, err := json.Marshal(messages)
	if err != nil {
		return 0
	}
	return len(b)
}

// hasMediaPart 判断 content parts 里是否含图片/视频(纯 text part 不算)。
func hasMediaPart(parts []map[string]any) bool {
	for _, p := range parts {
		switch p["type"] {
		case "image_url", "video_url":
			return true
		}
	}
	return false
}

// degradeOldestVisionMessage 把最早的一条媒体消息降级为一行占位,返回是否有改动。
// keep 是末尾要保留的媒体消息条数(传 1 即保留最近一轮刚附的那条)。
// 一次只降一条,体积由调用方重新序列化后决定还要不要继续降。
func degradeOldestVisionMessage(messages []map[string]any, keep int) bool {
	var idxs []int
	for i, m := range messages {
		if parts, ok := m["content"].([]map[string]any); ok && hasMediaPart(parts) {
			idxs = append(idxs, i)
		}
	}
	if len(idxs) <= keep {
		return false
	}
	i := idxs[0]
	messages[i] = map[string]any{"role": "user",
		"content": "[早期附件内容已移除(请求体过大,媒体不保留在上下文中;需要时按原参数重新调用工具查看)]"}
	return true
}

/* ---------------- 消息 token 估算 ---------------- */

// EstimateImageTokens 单张图片的粗略 token 估值(按常见 1024×1024 高细节图约 1105
// token 取整)。图片无法按字符估算,不单独计数会让附图后的预算检查严重偏低。
const EstimateImageTokens = 1024

// 视频 token 估算的三个口径:
//   - EstimateVideoFrameTokens 每帧的粗略 token 估值(480P 一帧按常见的视觉编码规模取 200);
//   - VideoMaxDurationSec 单次送入上下文的视频时长上限,与 video.MaxDurationSec 保持同步
//     (改一处必须改另一处,agent 包不依赖 video 包);
//   - EstimateVideoTokens 无 fps 信息时的默认估值(2fps × 上限时长)。
//
// 为什么按 fps 而不是定值:服务端按帧计费,10fps 的 60 秒视频是 2fps 的 5 倍。
// 旧实现取定值 8000,长视频会被严重低估,压缩阈值形同虚设(视频只能整段丢弃,损失极大)。
const (
	EstimateVideoFrameTokens = 200
	VideoMaxDurationSec      = 60
	EstimateVideoTokens      = 2 * VideoMaxDurationSec * EstimateVideoFrameTokens
	// estimateVideoTokensMax 单视频估算上限:避免极端 fps 下一条消息直接把窗口吃满
	// (真超窗由 agent/overflow.go 的重试兜底)。
	estimateVideoTokensMax = 60000
	// estimateVideoTokensMin 单视频估算下限(短片段也有开场画面的固定开销)。
	estimateVideoTokensMin = 2000
)

// estimateVideoPartTokens 按 part 里的 fps 估算单个视频的 token:
// 帧数按「fps × 上限时长」上界定(part 不带时长,无法知道真实长度,只能保守估),
// 再按上下限夹取。估算偏差由 token_bias 的 EMA 长期校准(带媒体时跳过校准)。
func estimateVideoPartTokens(fps float64) int {
	if fps <= 0 {
		fps = 2 // 与服务端默认帧率一致
	}
	if fps > 10 {
		fps = 10
	}
	n := int(fps * VideoMaxDurationSec * EstimateVideoFrameTokens)
	if n < estimateVideoTokensMin {
		return estimateVideoTokensMin
	}
	if n > estimateVideoTokensMax {
		return estimateVideoTokensMax
	}
	return n
}

// estimateTextTokens 按字符加权估算文本 token:
// 非 ASCII(中文等,1 字≈1 token)每字计 1;ASCII(约 4 字符≈1 token)按 ÷4 截断。
func estimateTextTokens(s string) int {
	cjk, ascii := 0, 0
	for _, r := range s {
		if r > 0x7f {
			cjk++
		} else {
			ascii++
		}
	}
	return cjk + ascii/4
}

// EstimateMessagesTokens 粗估消息 token:文本按字符加权,tool_calls 的参数 JSON 一并计入。
// vision 数组型 content(text part + image_url part)按 part 分别计入:
// 文本部分照常加权,图片部分按 estimateImageTokens 固定估值,避免附图后严重低估。
func EstimateMessagesTokens(messages []map[string]any) int {
	total := 0
	for _, m := range messages {
		switch c := m["content"].(type) {
		case string:
			total += estimateTextTokens(c)
		case []map[string]any:
			for _, part := range c {
				switch part["type"] {
				case "text":
					if s, ok := part["text"].(string); ok {
						total += estimateTextTokens(s)
					}
				case "image_url":
					total += EstimateImageTokens
				case "video_url":
					// fps 在 part 里(标准字段),据此按帧估算;没有则用默认口径
					fps := 0.0
					if v, ok := part["fps"].(float64); ok {
						fps = v
					}
					total += estimateVideoPartTokens(fps)
				}
			}
		}
		if tcRaw, ok := m["tool_calls"]; ok {
			switch arr := tcRaw.(type) {
			case []ToolCall:
				for _, tc := range arr {
					total += estimateTextTokens(tc.Function.Arguments)
				}
			case []any: // 防御:其他来源([]any 构建的 tool_calls)回退通用解析,避免静默低估
				for _, item := range arr {
					if mm, ok3 := item.(map[string]any); ok3 {
						if fn, ok4 := mm["function"].(map[string]any); ok4 {
							if args, ok5 := fn["arguments"].(string); ok5 {
								total += estimateTextTokens(args)
							}
						}
					}
				}
			}
		}
	}
	return total
}

// EstimateToolSchemasTokens 粗估工具 schema 的 token(每轮请求都会携带,
// 与 system prompt 一样属于「固定开销」)。递归统计所有字符串键与值。
func EstimateToolSchemasTokens(schemas []map[string]any) int {
	total := 0
	for _, s := range schemas {
		total += estimateValueTokens(s)
	}
	return total
}

// estimateValueTokens 递归估算任意 JSON 结构(字符串/对象/数组)的 token。
func estimateValueTokens(v any) int {
	switch t := v.(type) {
	case string:
		return estimateTextTokens(t)
	case map[string]any:
		n := 0
		for k, vv := range t {
			n += estimateTextTokens(k) + estimateValueTokens(vv)
		}
		return n
	case []any:
		n := 0
		for _, vv := range t {
			n += estimateValueTokens(vv)
		}
		return n
	case nil:
		return 0
	default: // 数字/布尔等
		return 1
	}
}

// MergeAdjacentUsers 合并相邻的 user 消息(免费裁剪可能把回合裁到只剩 user、
// 前端 inContext 过滤导致连续 user 等),保证发给模型的序列 user/assistant 交替,
// 避免部分 API 拒绝连续 user。
// 仅当两条 user 消息的 content 都是纯文本时才合并;vision 数组等非纯文本
// content 不合并(直接追加),避免数组被字符串拼接破坏。
// 摘要块永不被合并:它一旦被拼进真实的用户消息,那条消息的正文就以
// SummaryMsgPrefix 开头,后续压缩会把它当摘要正文吸收(见 SummaryAckPrompt)。
func MergeAdjacentUsers(msgs []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		if len(out) > 0 {
			last := out[len(out)-1]
			if lr, _ := last["role"].(string); lr == "user" && !IsSummaryBlock(last) {
				if cr, _ := m["role"].(string); cr == "user" && !IsSummaryBlock(m) {
					lc, lok := last["content"].(string)
					cc, cok := m["content"].(string)
					if lok && cok {
						last["content"] = lc + "\n\n" + cc
						continue
					}
				}
			}
		}
		out = append(out, m)
	}
	return out
}
