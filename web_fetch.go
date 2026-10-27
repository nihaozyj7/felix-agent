package main

/* 内置工具 web_fetch:抓取网页并转成 Markdown 正文。
 *
 * 具体抓取与转换逻辑在 felix/webdoc 包(HTTP 直取 → 无头浏览器渲染回退 →
 * HTML 转 Markdown + 噪音剪枝),本文件只负责参数解析与结果排版。
 */

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"felix/webdoc"
)

const (
	// webFetchDefaultChars 默认返回正文字符上限。
	webFetchDefaultChars = 8000
	// webFetchMaxChars 允许的最大正文字符上限。
	webFetchMaxChars = 30000
)

func init() {
	registerTool(&Tool{
		Name: "web_fetch",
		Description: "抓取网页并转成 Markdown 正文:已去掉导航/广告/脚本,相对链接与图片补成绝对地址,表格/列表/代码块保留结构。取正文前会先尝试 HTTP 直取;若页面正文靠 JS 渲染(SPA)或请求被拦截,自动改用无头浏览器执行 JS 后重取。" +
			"参数:url(必填,http/https,可省略协议);maxChars 返回正文长度上限(默认 8000,最大 30000);mode 抓取方式 auto(默认)/http(最快,不渲染)/browser(强制浏览器渲染,适合需要 JS 或强反爬的页面,单次约数秒到 20 秒)。" +
			"正文被截断时优先提高 maxChars;拿到空壳页或内容明显不全时改用 mode=browser。",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"url": { "type": "string", "description": "目标网页地址,如 https://example.com/doc 或 example.com/doc(自动补 https://)" },
				"maxChars": { "type": "number", "description": "可选:返回正文的字符上限,默认 8000,最大 30000" },
				"mode": { "type": "string", "enum": ["auto", "http", "browser"], "description": "可选:auto=先 HTTP,内容不足时自动改用无头浏览器(默认);http=只用 HTTP;browser=强制无头浏览器渲染(可执行 JS)" }
			},
			"required": ["url"]
		}`),
		Handler: runWebFetch,
	})
}

// runWebFetch web_fetch 工具入口。
func runWebFetch(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		URL      string `json:"url"`
		MaxChars int    `json:"maxChars"`
		Mode     string `json:"mode"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.URL) == "" {
		return "", fmt.Errorf("缺少 url")
	}
	maxChars := p.MaxChars
	if maxChars <= 0 {
		maxChars = webFetchDefaultChars
	}
	if maxChars > webFetchMaxChars {
		maxChars = webFetchMaxChars
	}
	res, err := webdoc.Fetch(ctx, webdoc.Options{
		URL:      p.URL,
		MaxChars: maxChars,
		Mode:     p.Mode,
	})
	if err != nil {
		return "", err
	}
	return formatWebFetchResult(res), nil
}

// formatWebFetchResult 拼装给模型阅读的结果文本(标题 + 地址 + 状态 + 正文)。
func formatWebFetchResult(res *webdoc.Result) string {
	var b strings.Builder
	if res.Title != "" {
		b.WriteString("标题: " + res.Title + "\n")
	}
	b.WriteString("地址: " + res.URL + "\n")
	fmt.Fprintf(&b, "状态: HTTP %d,正文 %d 字符%s\n", res.StatusCode, len([]rune(res.Markdown)), truncateSuffix(res.Truncated))
	if note := strings.TrimSpace(res.Note); note != "" {
		b.WriteString("说明: " + note + "\n")
	}
	if strings.TrimSpace(res.Markdown) == "" {
		b.WriteString("\n(页面没有可提取的正文;可尝试 mode=browser 重新抓取)\n")
		return b.String()
	}
	b.WriteString("\n" + strings.TrimSpace(res.Markdown) + "\n")
	return b.String()
}

// truncateSuffix 正文被截断时返回提示后缀。
func truncateSuffix(truncated bool) string {
	if truncated {
		return "(已截断)"
	}
	return ""
}

/* 设计说明:
 * - 网络抓取属于只读操作,与 grep/ls 同样默认放行(ReadOnly 为 true);
 * - 结果体积由工具自身 maxChars 兜底,故在 feedResult 里视为"已摘要化结果"
 *   全文回填,不再落盘成预览(否则模型只看到前几千字)。
 */
