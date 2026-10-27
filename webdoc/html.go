package webdoc

import (
	"strings"

	"golang.org/x/net/html"
)

// blockTags 需要独占一行的标签(转换纯文本时用于分段)。
var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"div": true, "dl": true, "dd": true, "dt": true, "fieldset": true,
	"figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true,
	"ol": true, "p": true, "pre": true, "section": true, "table": true,
	"tr": true, "ul": true, "br": true,
}

// skipTags 内容整体丢弃的标签(脚本/样式等噪音)。
var skipTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"svg": true, "canvas": true, "iframe": true,
}

// docToMarkdown 把一次抓取结果转成 (标题, Markdown 正文)。
func docToMarkdown(doc *httpDoc) (string, string) {
	// 非 HTML 内容(纯文本 / JSON / Markdown 源文件)原样返回
	if ct := strings.ToLower(doc.contentType); ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		return "", strings.TrimSpace(doc.body)
	}
	title, text := parseHTML(doc.body)
	return title, text
}

// parseHTML 解析 HTML,返回标题与按块级标签分段的纯文本。
// Markdown 结构化转换见 markdown.go。
func parseHTML(source string) (string, string) {
	root, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return "", collapseBlank(source)
	}
	var (
		title string
		buf   strings.Builder
	)
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.ElementNode:
			nodeName := strings.ToLower(n.Data)
			if skipTags[nodeName] {
				return
			}
			if nodeName == "title" && title == "" {
				title = strings.TrimSpace(textContent(n))
				return
			}
			// 块级标签前后各补一个换行,让文本按段分开
			block := blockTags[nodeName]
			if block {
				buf.WriteString("\n")
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			if block {
				buf.WriteString("\n")
			}
			return
		case html.TextNode:
			buf.WriteString(n.Data)
			return
		default:
			// document/doctype/comment 等:继续遍历子节点
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return title, collapseBlank(buf.String())
}

// textContent 取节点下全部文本。
func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
			return
		}
		if node.Type == html.ElementNode && skipTags[strings.ToLower(node.Data)] {
			return
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// collapseBlank 逐行修剪空白并压缩连续空行。
func collapseBlank(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := true // 抑制开头空行
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			if blank {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// looksDynamic 判断正文是否疑似"空壳页面"(需要 JS 才有内容)。
func looksDynamic(res *Result) bool {
	body := strings.TrimSpace(res.Markdown)
	if len([]rune(body)) < 400 {
		return true
	}
	lower := strings.ToLower(body)
	for _, hint := range []string{"enable javascript", "requires javascript", "请开启 javascript", "请启用javascript", "正在加载", "loading..."} {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}
