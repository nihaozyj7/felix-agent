package main

/* 内置工具 web_fetch:抓取网页并转成 Markdown 全文直接落盘。
 *
 * 具体抓取与转换逻辑在 felix/webdoc 包(HTTP 直取 → 无头浏览器渲染回退 →
 * HTML 转 Markdown + 噪音剪枝),本文件只负责参数解析、落盘与回执排版。
 *
 * 为什么不把正文回填给模型:
 *   - 旧实现按 maxChars(默认 8000/上限 30000)截断,再被回填预览(4000/动态)二次截断,
 *     模型常把「预览截断」当成抓取失败而改用 pwsh 重新下载/解析;
 *   - 现在抓取结果全文写入对话 toolcache 文件,工具只返回标题/地址/状态/长度/路径,
 *     模型需要内容时自己用 read / grep 读该路径(可按 start_line/end_line 分页)。
 */

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"felix/webdoc"
)

func init() {
	registerTool(&Tool{
		Name:     "web_fetch",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"url": { "type": "string", "description": "目标网页地址,如 https://example.com/doc 或 example.com/doc(自动补 https://)" },
				"mode": { "type": "string", "enum": ["auto", "http", "browser"], "description": "可选:auto=先 HTTP,内容不足时自动改用无头浏览器(默认);http=只用 HTTP;browser=强制无头浏览器渲染(可执行 JS)" }
			},
			"required": ["url"]
		}`),
		Handler: runWebFetch,
	})
}

// runWebFetch web_fetch 工具入口:抓取全文落盘,返回执行回执(不含正文)。
func runWebFetch(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		URL  string `json:"url"`
		Mode string `json:"mode"`
	}
	if err := decodeToolArgs(args, &p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.URL) == "" {
		return "", fmt.Errorf("缺少 url")
	}
	res, err := webdoc.Fetch(ctx, webdoc.Options{
		URL:        p.URL,
		Mode:       p.Mode,
		NoTruncate: true,
	})
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(res.Markdown)
	var sb strings.Builder
	if res.Title != "" {
		fmt.Fprintf(&sb, "标题: %s\n", res.Title)
	}
	fmt.Fprintf(&sb, "地址: %s\n", res.URL)
	fmt.Fprintf(&sb, "状态: HTTP %d\n", res.StatusCode)
	if note := strings.TrimSpace(res.Note); note != "" {
		fmt.Fprintf(&sb, "说明: %s\n", note)
	}
	if body == "" {
		sb.WriteString("正文: 0 字符(页面没有可提取的正文;可尝试 mode=browser 重新抓取)\n")
		return sb.String(), nil
	}
	path, werr := writeToolCacheExt(ctxConvId(ctx), "web_fetch", args, res.Markdown, ".md")
	if werr != nil {
		return "", fmt.Errorf("正文已抓取(%d 字符)但写入缓存文件失败: %w", len([]rune(body)), werr)
	}
	fmt.Fprintf(&sb, "正文字符数: %d\n", len([]rune(body)))
	fmt.Fprintf(&sb, "正文全文已保存: %s\n", path)
	sb.WriteString("需要内容时请用 read 读取该路径(可按 start_line/end_line 分页),或用 grep 检索该文件;工具不再回填或截断正文。")
	return sb.String(), nil
}
