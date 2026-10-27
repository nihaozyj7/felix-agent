package webdoc

import (
	"strings"

	"golang.org/x/net/html"
)

// docToMarkdown 把一次抓取结果转成 (标题, Markdown 正文)。
func docToMarkdown(doc *httpDoc) (string, string) {
	// 非 HTML 内容(纯文本 / JSON / Markdown 源文件)原样返回
	if ct := strings.ToLower(doc.contentType); ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		return "", strings.TrimSpace(doc.body)
	}
	return markdownFromHTML(doc.body, doc.finalURL)
}

// textContent 取节点下全部文本(跳过脚本/样式等无用子树,保留原始换行)。
func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
			return
		}
		if node.Type == html.ElementNode && dropTags[strings.ToLower(node.Data)] {
			return
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// collapseBlank 修剪行尾空白并压缩连续空行。
// 注意:行首缩进必须保留(列表嵌套与代码块依赖缩进)。
func collapseBlank(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := true // 抑制开头空行
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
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
