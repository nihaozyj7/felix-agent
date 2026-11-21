package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

/* ================= 后续推荐(正常结束后预测用户接下来要发的话) =================
 *
 * 用法:前端在对话正常结束(done 事件)后调用 GenerateSuggestions,把最近几条
 * 用户提问与 AI 最后的回复原文传上来(截取由后端统一做),后端用**当前对话模型**
 * 但关闭思考发一次非流式请求,解析出几条短句给前端做一键发送的推荐条。
 *
 * 生命周期:推荐只是锦上添花,但每条回复结束都额外发一次请求。前端用 token 丢弃
 * 过期结果并不代表请求已经停下——后端必须能取消,否则用户已经发了下一条消息,
 * 推荐请求还在占上游并发。这里给每次推荐一个可取消 ctx + 专用短超时,
 * 新消息(StartStream)/停止生成(StopStream)/新一轮推荐都会取消上一个。
 * 「切换对话」目前没有 Go 侧钩子(纯前端状态),靠 18s 超时兜底,且前端会丢弃结果。
 */

const (
	suggestUserMsgLimit = 5   // 携带最近几条用户提问
	suggestUserMsgSide  = 30  // 每条提问保留前/后各多少字
	suggestReplyLimit   = 500 // AI 最后回复从后往前保留多少字
	suggestItemLimit    = 3   // 最多推荐几条
	suggestItemMaxRune  = 60  // 单条推荐超过该长度视为段落,直接丢弃
)

// suggestTimeout 追问推荐的专用超时(与对话请求无关):推荐晚到就没有价值,
// 不能让一次请求长期占用上游并发。声明为变量便于测试覆盖。
var suggestTimeout = 18 * time.Second

// 推荐请求的单飞与取消:同一时刻只保留最近一次,新请求/显式取消即作废旧请求。
var (
	suggestMu     sync.Mutex
	suggestCancel context.CancelFunc
	suggestSeq    uint64
)

// beginSuggestion 为一次推荐创建可取消 ctx(挂在 App 生命周期上下文下),
// 并登记为「当前推荐请求」。新请求会取消上一个(推荐结果只对最近一次有效)。
// 返回的 done 在请求结束时清理登记;期间若已被新请求/取消操作取代,不覆盖新登记。
func (a *App) beginSuggestion() (context.Context, func()) {
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, suggestTimeout)
	suggestMu.Lock()
	prev := suggestCancel
	suggestCancel = cancel
	suggestSeq++
	seq := suggestSeq
	suggestMu.Unlock()
	if prev != nil {
		prev()
	}
	return ctx, func() {
		cancel()
		suggestMu.Lock()
		if suggestSeq == seq {
			suggestCancel = nil
		}
		suggestMu.Unlock()
	}
}

// cancelSuggestions 取消正在进行的追问推荐请求(新消息/停止生成时调用)。
func cancelSuggestions() {
	suggestMu.Lock()
	cancel := suggestCancel
	suggestCancel = nil
	suggestSeq++
	suggestMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SuggestInput 后续推荐的输入(前端传原文,截取在后端完成)。
type SuggestInput struct {
	Model        string   `json:"model"`        // 当前对话使用的模型(空 = 设置里的默认模型)
	UserMessages []string `json:"userMessages"` // 最近的用户提问(时间正序,只取末尾若干条)
	LastReply    string   `json:"lastReply"`    // AI 最后一条回复正文
}

// SuggestResult 后续推荐结果;Items 为空且 Error 非空表示这次没生成成功。
type SuggestResult struct {
	Items []string `json:"items"`
	Error string   `json:"error"`
}

// GenerateSuggestions 用当前对话模型(关闭思考)生成几条「用户接下来可能会发」的短句。
// 任一前置条件不满足(开关关闭、未配置密钥/模型、模型返回空)都返回空 Items,
// 前端据此静默不显示推荐条——推荐是锦上添花,失败不该打扰用户。
func (a *App) GenerateSuggestions(in SuggestInput) SuggestResult {
	cfg := a.loadSettings()
	if !cfg.FollowupSuggest {
		return SuggestResult{}
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return SuggestResult{Error: "未配置 API 密钥"}
	}
	model := resolveModel(in.Model, cfg)
	if model == "" {
		return SuggestResult{Error: "未配置模型"}
	}
	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}

	prompt := promptText("suggest", map[string]any{
		"UserMessages": userMessageDigest(in.UserMessages),
		"LastReply":    tailDigest(in.LastReply, suggestReplyLimit),
		"Count":        suggestItemLimit,
	})

	/* 取消语义:新消息/停止/新一轮推荐会 cancel 这次请求;18s 专用超时兜底 */
	ctx, done := a.beginSuggestion()
	defer done()

	/* 关闭思考:推荐只是猜几句短话,思考态纯属浪费延迟与 token */
	reply, err := callLLMWithParams(ctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil,
		thinkingParamFor(model, thinkingOff))
	if err != nil {
		return SuggestResult{Error: "推荐生成失败:" + err.Error()}
	}
	items := parseSuggestions(reply, suggestItemLimit)
	if len(items) == 0 {
		return SuggestResult{Error: "推荐生成失败:模型未返回可用内容"}
	}
	return SuggestResult{Items: items}
}

// userMessageDigest 把最近的用户提问拼成清单:每条折叠换行、只留前/后各
// suggestUserMsgSide 字(太长的中间部分对「猜接下来要说什么」没有价值)。
func userMessageDigest(msgs []string) string {
	cleaned := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if s := strings.Join(strings.Fields(m), " "); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) > suggestUserMsgLimit {
		cleaned = cleaned[len(cleaned)-suggestUserMsgLimit:]
	}
	lines := make([]string, 0, len(cleaned))
	for _, m := range cleaned {
		lines = append(lines, "- "+middleDigest(m, suggestUserMsgSide))
	}
	return strings.Join(lines, "\n")
}

// middleDigest 截取字符串的「开头 n 字 + 结尾 n 字」,中间用省略号连接。
func middleDigest(s string, n int) string {
	r := []rune(s)
	if len(r) <= n*2 {
		return s
	}
	return string(r[:n]) + "…" + string(r[len(r)-n:])
}

// tailDigest 从后往前截取末尾 n 字(超长时前面加省略号)。
func tailDigest(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}

// parseSuggestions 从模型回复里解析推荐短句:优先 JSON(对象 items / 纯数组),
// 解析不到再退化为「一行一句」;两种格式都经过同一套清洗与截断。
func parseSuggestions(raw string, limit int) []string {
	var lines []string
	if items, ok := parseSuggestionJSON(raw); ok {
		lines = items
	} else {
		lines = strings.Split(raw, "\n")
	}
	out := make([]string, 0, limit)
	seen := map[string]bool{}
	for _, line := range lines {
		s := cleanSuggestion(line)
		if s == "" || seen[s] || len([]rune(s)) > suggestItemMaxRune {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// parseSuggestionJSON 尝试按 JSON 解析:{"items":[...]} 或 ["...","..."]。
func parseSuggestionJSON(raw string) ([]string, bool) {
	if s := extractJSON(raw); s != "" {
		var obj struct {
			Items []string `json:"items"`
		}
		if json.Unmarshal([]byte(s), &obj) == nil && len(obj.Items) > 0 {
			return obj.Items, true
		}
	}
	i, j := strings.Index(raw, "["), strings.LastIndex(raw, "]")
	if i >= 0 && j > i {
		var arr []string
		if json.Unmarshal([]byte(raw[i:j+1]), &arr) == nil && len(arr) > 0 {
			return arr, true
		}
	}
	return nil, false
}

// cleanSuggestion 清洗单行推荐:去掉编号、项目符号、引号与首尾标点空白。
func cleanSuggestion(line string) string {
	s := strings.TrimSpace(line)
	s = strings.Trim(s, "·•-—*\"'`、，,。;；:：")
	s = strings.TrimSpace(s)
	/* 去掉「1. 」「2、」「- 」这类列表前缀(含中文全角数字以外的常规写法) */
	for _, sep := range []string{". ", "、", "）", ") ", ": ", "：", "．"} {
		if i := strings.Index(s, sep); i > 0 && i <= 3 && isDigits(s[:i]) {
			s = strings.TrimSpace(s[i+len(sep):])
			break
		}
	}
	return strings.Trim(s, "\"'` ")
}

// isDigits 判断前缀是否纯数字(用于剔除「1. xxx」这类编号)。
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
