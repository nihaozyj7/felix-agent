package builtinmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

/* ================= DeepSeek 网页搜索 =================
 *
 * 官方文档:https://api-docs.deepseek.com/zh-cn/api/search
 * POST <base>/v1/tools/search,请求头 Authorization: Bearer <API Key>。
 * 按请求次数计费(1,000 次 5 元),只读工具,默认放行。
 */

const (
	deepSeekDefaultBase  = "https://api.deepseek.com" // 默认服务地址
	deepSeekSearchPath   = "/v1/tools/search"         // 搜索端点
	searchDefaultCount   = 8                          // 未指定 count 时的条数
	searchMinCount       = 1                          // count 下限(官方 1~50)
	searchMaxCount       = 50                         // count 上限
	searchMaxQueryRunes  = 128                        // query 长度上限(Unicode 字符)
	searchContentPerPage = 1500                       // need_content 时每条正文截断
	searchTimeout        = 30 * time.Second           // 单次请求超时
	searchBodyLimit      = 4 << 20                    // 响应体读取上限 4MB
)

// searchToolDesc 工具描述:写清使用时机与搜索语法,降低无谓调用
const searchToolDesc = `用 DeepSeek 官方搜索引擎检索公开网页,返回标题、链接与摘要(可选网页正文)。

何时使用:需要当前/最新信息、需要官方文档或资料出处、需要多个来源交叉验证时;已知具体网址请改用 web_fetch。

搜索语法(直接写进 query):site:github.com 限定站点、-site:example.com 排除站点、-词 排除词、"精确短语" 精确匹配、lang:zh,en 限定语言、after:2025 / before:2026-01-01 限定日期。

建议:一次 query 表达一个明确意图;需要多角度覆盖时分多次调用;摘要已足够时不要再抓取原页。`

// searchRequest 搜索请求体(未知字段会被服务端忽略)
type searchRequest struct {
	Query       string `json:"query"`
	Count       int    `json:"count,omitempty"`
	OriQuestion string `json:"ori_question,omitempty"`
	NeedContent bool   `json:"need_content,omitempty"`
}

// searchItem 单条搜索结果
type searchItem struct {
	RerankScore float64 `json:"rerank_score"`
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Snippet     string  `json:"snippet"`
	Summary     string  `json:"summary"`
	Content     string  `json:"content"`
	SiteName    *string `json:"site_name"`
	SiteIcon    *string `json:"site_icon"`
	Date        *string `json:"date"`
	Authority   int     `json:"authority"`
}

// searchResponse 搜索响应体
type searchResponse struct {
	Results []searchItem `json:"results"`
}

// apiErrorBody OpenAI 兼容的错误响应
type apiErrorBody struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

// newDeepSeekServer 构造 DeepSeek 搜索 MCP server(单工具 search)
func newDeepSeekServer(cfg ConfigFunc) *server.MCPServer {
	s := server.NewMCPServer(DeepSeekName, Version, server.WithToolCapabilities(true))

	tool := mcp.NewTool("search",
		mcp.WithTitleAnnotation("网页搜索"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithDescription(searchToolDesc),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("搜索词,1~128 个字符,支持 site:/lang:/after: 等语法"),
		),
		mcp.WithInteger("count",
			mcp.Description("返回条数 1~50,默认 8"),
		),
		mcp.WithString("ori_question",
			mcp.Description("触发本次搜索的用户原始问题,有助于理解意图(可选)"),
		),
		mcp.WithBoolean("need_content",
			mcp.Description("是否返回网页正文(默认 false,正文较费上下文)"),
		),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return runDeepSeekSearch(ctx, cfg, req)
	})
	return s
}

// runDeepSeekSearch 执行一次搜索并把结果排版成 Markdown 文本
func runDeepSeekSearch(ctx context.Context, cfg ConfigFunc, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	query := strings.TrimSpace(argString(args, "query"))
	if query == "" {
		return mcp.NewToolResultError("query 不能为空"), nil
	}
	if n := len([]rune(query)); n > searchMaxQueryRunes {
		return mcp.NewToolResultError(fmt.Sprintf("query 过长(%d 字符),最多 %d 个字符", n, searchMaxQueryRunes)), nil
	}
	count := argInt(args, "count", searchDefaultCount)
	if count < searchMinCount {
		count = searchMinCount
	}
	if count > searchMaxCount {
		count = searchMaxCount
	}

	var c Config
	if cfg != nil {
		c = cfg()
	}
	apiKey := strings.TrimSpace(c.APIKey)
	if apiKey == "" {
		return mcp.NewToolResultError("未配置 DeepSeek 搜索密钥:请在 设置 → MCP 的「DeepSeek 网页搜索」中填写 API Key"), nil
	}
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		base = deepSeekDefaultBase
	}

	body, err := json.Marshal(searchRequest{
		Query:       query,
		Count:       count,
		OriQuestion: strings.TrimSpace(argString(args, "ori_question")),
		NeedContent: argBool(args, "need_content", false),
	})
	if err != nil {
		return mcp.NewToolResultError("构造请求失败: " + err.Error()), nil
	}

	status, raw, err := postSearch(ctx, base+deepSeekSearchPath, apiKey, body)
	if err != nil {
		return mcp.NewToolResultError("搜索请求失败: " + err.Error()), nil
	}
	if status != http.StatusOK {
		return mcp.NewToolResultError(searchErrorMessage(status, raw)), nil
	}

	var resp searchResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return mcp.NewToolResultError("解析搜索响应失败: " + err.Error()), nil
	}
	if len(resp.Results) == 0 {
		return mcp.NewToolResultText(fmt.Sprintf("搜索「%s」没有命中任何结果。可换用更短的关键词,或去掉 site:/lang: 等限定条件重试。", query)), nil
	}
	return mcp.NewToolResultText(formatSearchResults(query, resp.Results)), nil
}

// postSearch 发送搜索请求,返回状态码与响应体
func postSearch(ctx context.Context, url, apiKey string, body []byte) (int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	res, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, searchBodyLimit))
	if err != nil {
		return res.StatusCode, nil, err
	}
	return res.StatusCode, raw, nil
}

// searchErrorMessage 把 HTTP 错误码翻成可执行的中文提示(官方错误码表)
func searchErrorMessage(status int, raw []byte) string {
	detail := ""
	var e apiErrorBody
	if err := json.Unmarshal(raw, &e); err == nil {
		detail = strings.TrimSpace(e.Error.Message)
	}
	if detail == "" {
		detail = strings.TrimSpace(string(raw))
	}
	var hint string
	switch {
	case status == http.StatusUnauthorized:
		hint = "API Key 缺失或无效,请到 设置 → MCP 检查搜索密钥"
	case status == http.StatusPaymentRequired:
		hint = "账户余额不足,请先充值"
	case status == http.StatusForbidden:
		hint = "请求被安全策略拒绝,请调整查询内容"
	case status == http.StatusNotFound:
		hint = "搜索端点不存在,请检查设置里的服务地址(应为 https://api.deepseek.com)"
	case status == http.StatusRequestTimeout:
		hint = "请求体读取超时,可稍后重试"
	case status == http.StatusRequestEntityTooLarge:
		hint = "请求体过大,请缩短 query"
	case status == http.StatusTooManyRequests:
		hint = "超过 QPS 限制,稍等片刻后重试"
	case status >= 500:
		hint = "服务端错误,可稍后重试"
	default:
		hint = "请求不合法"
	}
	if detail != "" {
		return fmt.Sprintf("搜索失败(HTTP %d):%s(%s)", status, hint, truncateRunes(detail, 300))
	}
	return fmt.Sprintf("搜索失败(HTTP %d):%s", status, hint)
}

// formatSearchResults 把结果排版成模型易读的 Markdown 列表
func formatSearchResults(query string, items []searchItem) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "搜索「%s」命中 %d 条结果(按相关度排序):\n\n", query, len(items))
	for i, it := range items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = it.URL
		}
		fmt.Fprintf(&sb, "%d. **%s**\n", i+1, title)
		if it.URL != "" {
			fmt.Fprintf(&sb, "   %s\n", it.URL)
		}
		if meta := searchItemMeta(it); meta != "" {
			fmt.Fprintf(&sb, "   %s\n", meta)
		}
		text := strings.TrimSpace(it.Summary)
		if text == "" {
			text = strings.TrimSpace(it.Snippet)
		}
		if text != "" {
			fmt.Fprintf(&sb, "   %s\n", text)
		}
		if c := strings.TrimSpace(it.Content); c != "" {
			fmt.Fprintf(&sb, "   正文节选:%s\n", truncateRunes(collapseWhitespace(c), searchContentPerPage))
		}
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// searchItemMeta 拼装「站点 · 日期 · 评分」一行元信息
func searchItemMeta(it searchItem) string {
	var parts []string
	if it.SiteName != nil && strings.TrimSpace(*it.SiteName) != "" {
		parts = append(parts, strings.TrimSpace(*it.SiteName))
	}
	if it.Date != nil {
		if d := strings.TrimSpace(*it.Date); len(d) >= 10 {
			parts = append(parts, d[:10]) // 只留 YYYY-MM-DD
		}
	}
	if it.RerankScore > 0 {
		parts = append(parts, fmt.Sprintf("评分 %.1f", it.RerankScore))
	}
	if it.Authority > 0 {
		parts = append(parts, fmt.Sprintf("权威 %d", it.Authority))
	}
	return strings.Join(parts, " · ")
}

/* ---------------- 参数与文本小工具 ---------------- */

// argString 读取字符串参数(非字符串类型按空处理)
func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

// argInt 读取整数参数(JSON 数字反序列化为 float64),缺失或类型不符时用默认值
func argInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return def
}

// argBool 读取布尔参数,缺失或类型不符时用默认值
func argBool(args map[string]any, key string, def bool) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return def
}

// collapseWhitespace 把连续空白压成单个空格(搜索结果正文常带大量换行)
func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// truncateRunes 按字符(而非字节)截断,避免切碎多字节字符
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
