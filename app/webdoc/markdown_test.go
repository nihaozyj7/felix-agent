package webdoc

import (
	"strings"
	"testing"
)

// htmlDoc 构造一个 httpDoc 便于直接测转换(不经过网络)。
func htmlDoc(body string) *httpDoc {
	return &httpDoc{status: 200, finalURL: "https://example.com/dir/page.html", body: body, contentType: "text/html; charset=utf-8"}
}

func TestMarkdownStructure(t *testing.T) {
	page := `<!doctype html><html><head><title>标题页</title></head><body>
		<h1>一级标题</h1>
		<h2>二级标题</h2>
		<p>正文段落,包含 <strong>加粗</strong> 与 <em>斜体</em> 以及 <a href="/rel/link">相对链接</a>。</p>
		<ul><li>条目一</li><li>条目二<ul><li>子条目</li></ul></li></ul>
		<ol><li>第一步</li><li>第二步</li></ol>
		<blockquote>引用的一句话</blockquote>
		<pre><code class="language-go">package main

func main() {}</code></pre>
		<table><thead><tr><th>列A</th><th>列B</th></tr></thead>
		<tbody><tr><td>1</td><td>2</td></tr></tbody></table>
		<p><img src="/img/a.png" alt="示意图"></p>
		<hr>
	</body></html>`

	title, md := docToMarkdown(htmlDoc(page))
	if title != "标题页" {
		t.Fatalf("标题 = %q", title)
	}
	wants := []string{
		"# 一级标题",
		"## 二级标题",
		"**加粗**",
		"*斜体*",
		"[相对链接](https://example.com/rel/link)",
		"- 条目一",
		"- 条目二",
		"  - 子条目",
		"1. 第一步",
		"2. 第二步",
		"> 引用的一句话",
		"```go",
		"func main() {}",
		"| 列A | 列B |",
		"| --- | --- |",
		"![示意图](https://example.com/img/a.png)",
	}
	for _, w := range wants {
		if !strings.Contains(md, w) {
			t.Fatalf("Markdown 缺少 %q:\n%s", w, md)
		}
	}
	// 表格分隔行与数据行
	if !strings.Contains(md, "| 1 | 2 |") {
		t.Fatalf("表格数据行缺失:\n%s", md)
	}
}

func TestMarkdownPruneNoise(t *testing.T) {
	page := `<html><body>
		<nav class="navbar"><a href="/">首页</a></nav>
		<div class="sidebar">侧边栏广告</div>
		<footer>版权所有</footer>
		<script>var secret = 1;</script>
		<article>
			<h1>真正的正文</h1>
			<p>这里是文章主体内容,需要在转换后保留下来。</p>
		</article>
	</body></html>`

	_, md := docToMarkdown(htmlDoc(page))
	for _, bad := range []string{"首页", "侧边栏广告", "版权所有", "secret"} {
		if strings.Contains(md, bad) {
			t.Fatalf("噪音未被剪枝 %q:\n%s", bad, md)
		}
	}
	if !strings.Contains(md, "真正的正文") || !strings.Contains(md, "文章主体内容") {
		t.Fatalf("主体内容丢失:\n%s", md)
	}
}

func TestMarkdownCJKSpacing(t *testing.T) {
	// 中文换行不应被折叠成空格
	page := "<html><body><p>第一句\n第二句</p><p>hello\nworld</p></body></html>"
	_, md := docToMarkdown(htmlDoc(page))
	if !strings.Contains(md, "第一句第二句") {
		t.Fatalf("中文之间的换行不应补空格:\n%s", md)
	}
	if !strings.Contains(md, "hello world") {
		t.Fatalf("英文之间的换行应补空格:\n%s", md)
	}
}

func TestMarkdownRelativeWithoutBase(t *testing.T) {
	doc := &httpDoc{body: `<p><a href="rel">x</a></p>`, contentType: "text/html"}
	_, md := docToMarkdown(doc)
	if !strings.Contains(md, "[x](rel)") {
		t.Fatalf("没有基准地址时应保留原链接:\n%s", md)
	}
}

func TestMarkdownEscapesTableCellPipe(t *testing.T) {
	page := "<table><tr><th>a|b</th></tr><tr><td>c</td></tr></table>"
	_, md := docToMarkdown(htmlDoc(page))
	if !strings.Contains(md, `a\|b`) {
		t.Fatalf("单元格竖线应转义:\n%s", md)
	}
}
