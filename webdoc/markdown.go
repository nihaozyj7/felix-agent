package webdoc

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

/* ---------------- 噪音词表 ---------------- */

// dropTags 整棵子树直接丢弃的标签。
var dropTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"svg": true, "canvas": true, "iframe": true, "head": true,
	"form": true, "button": true, "input": true, "select": true, "textarea": true,
}

// semanticNoiseTags 语义上不属于正文的标签:整棵剪掉(文本占全页过半时保留,防布局异常站点误杀)。
var semanticNoiseTags = map[string]bool{
	"nav": true, "aside": true, "footer": true, "dialog": true,
}

// noiseWords class/id/role 分词后命中这些词元视为页面噪音(导航/广告/评论等)。
// 用「词元精确相等」而不是子串匹配:否则 blogindex 会命中 login、canvassador 会命中 nav。
var noiseWords = map[string]bool{
	"nav": true, "navbar": true, "navigation": true, "menu": true,
	"sidebar": true, "side": true, "footer": true, "breadcrumb": true,
	"cookie": true, "advert": true, "adsbygoogle": true, "banner": true,
	"share": true, "social": true, "related": true, "recommend": true,
	"comment": true, "comments": true, "subscribe": true, "newsletter": true,
	"popup": true, "modal": true, "toolbar": true, "copyright": true,
	"backtop": true, "login": true, "skip": true,
}

// mainHints 主体内容容器的 class/id 词元线索。
var mainHints = map[string]bool{
	"article": true, "content": true, "post": true, "entry": true,
	"main": true, "markdown": true, "blogindex": true,
}

/* ---------------- 入口 ---------------- */

// markdownFromHTML 把 HTML 转成 (标题, Markdown 正文)。
// baseURL 用于把相对链接/图片地址补全成绝对地址。
func markdownFromHTML(source, baseURL string) (string, string) {
	root, err := html.Parse(strings.NewReader(source))
	if err != nil {
		// 解析失败(残缺 HTML)时退化为纯文本
		return "", collapseBlank(source)
	}
	title := findTitle(root)
	total := len([]rune(textContent(root)))
	pruneNoise(root, total)
	content := pickMain(root, total)
	r := &mdRenderer{base: parseBase(baseURL)}
	r.renderChildren(content)
	return title, collapseBlank(string(r.out))
}

// parseBase 解析基准地址(失败返回 nil,此时链接保持原样)。
func parseBase(baseURL string) *url.URL {
	if baseURL == "" {
		return nil
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	return u
}

// findTitle 取 <title> 文本(没有则返回空)。
func findTitle(root *html.Node) string {
	var title string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if title != "" {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "title") {
			title = strings.TrimSpace(textContent(n))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return title
}

/* ---------------- 噪音剪枝与主体定位 ---------------- */

// pruneNoise 删除脚本/样式等无用子树,以及文本占比很小的噪音容器。
// 先收集再删除,避免遍历过程中修改树导致指针失效。
func pruneNoise(root *html.Node, total int) {
	var doomed []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				walk(c)
				continue
			}
			tag := strings.ToLower(c.Data)
			if dropTags[tag] {
				doomed = append(doomed, c)
				continue
			}
			textLen := len([]rune(textContent(c)))
			// 语义噪音标签(nav/aside/footer):文本占全页过半时保留,避免误杀布局怪异的站点
			if semanticNoiseTags[tag] && (total == 0 || textLen*2 < total) {
				doomed = append(doomed, c)
				continue
			}
			// 噪音容器:命中关键词且文本量不足以构成正文时才删,避免误杀主体
			if isNoisyContainer(c) && textLen*100 < total*15 {
				doomed = append(doomed, c)
				continue
			}
			walk(c)
		}
	}
	walk(root)
	for _, n := range doomed {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}

// containerTokens 把元素的 class/id/role 拆成小写词元。
func containerTokens(n *html.Node) []string {
	return sigTokens(attr(n, "class") + " " + attr(n, "id") + " " + attr(n, "role"))
}

// isNoisyContainer 判断元素 class/id/role 分词后是否命中噪音词元。
func isNoisyContainer(n *html.Node) bool {
	for _, t := range containerTokens(n) {
		if noiseWords[t] {
			return true
		}
	}
	return false
}

// pickMain 定位主体内容容器:优先 <article>/<main>/role=main/命中主体线索的
// 容器中文本量最大者;若它占全页文本不足 35%,则退回整个文档。
func pickMain(root *html.Node, total int) *html.Node {
	var best *html.Node
	bestLen := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			tag := strings.ToLower(n.Data)
			if tag == "article" || tag == "main" || isMainCandidate(n) {
				if l := len([]rune(textContent(n))); l > bestLen {
					best, bestLen = n, l
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if best != nil && total > 0 && bestLen*100/total >= 35 {
		return best
	}
	return root
}

// isMainCandidate 判断元素 class/id/role 是否命中主体内容线索。
func isMainCandidate(n *html.Node) bool {
	if strings.EqualFold(attr(n, "role"), "main") {
		return true
	}
	for _, t := range containerTokens(n) {
		if mainHints[t] {
			return true
		}
	}
	return false
}

// sigTokens 把 class/id/role 拆成小写词元:按非字母数字切分,并按驼峰再拆。
// 例:"Header-menuItem" → ["header", "menu", "item"]。
func sigTokens(sig string) []string {
	out := make([]string, 0, 8)
	var cur []rune
	prevLower := false
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	for _, r := range sig {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if unicode.IsUpper(r) && prevLower {
				flush()
			}
			cur = append(cur, r)
			prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
		default:
			flush()
			prevLower = false
		}
	}
	flush()
	return out
}

/* ---------------- Markdown 渲染 ---------------- */

// mdRenderer 把 DOM 子树渲染成 Markdown 文本。
type mdRenderer struct {
	base *url.URL
	out  []byte
}

func (r *mdRenderer) renderChildren(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		r.renderNode(c)
	}
}

func (r *mdRenderer) renderNode(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		r.writeText(n.Data)
	case html.ElementNode:
		r.renderElement(n)
	default:
		// 注释/doctype:忽略
	}
}

// ensureNL 保证输出末尾至少有 count 个换行,并去掉行尾多余空白。
func (r *mdRenderer) ensureNL(count int) {
	out := strings.TrimRight(string(r.out), " \t\n")
	r.out = []byte(out)
	if len(r.out) == 0 {
		return
	}
	nl := len(string(r.out)) - len(strings.TrimRight(out, "\n"))
	if nl < count {
		r.out = append(r.out, strings.Repeat("\n", count-nl)...)
	}
}

// writeText 写入行内文本:折叠连续空白;中文之间不额外插入空格。
func (r *mdRenderer) writeText(s string) {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = collapseSpaces(s)
	if s == "" {
		return
	}
	if len(r.out) == 0 || r.out[len(r.out)-1] == '\n' {
		s = strings.TrimLeft(s, " ")
	}
	if s == "" {
		return
	}
	r.out = append(r.out, s...)
}

// writeRaw 原样写入(链接/标记等已经成形的片段)。
func (r *mdRenderer) writeRaw(s string) {
	r.out = append(r.out, s...)
}

// block 渲染块级元素:前后各留一个空行。
func (r *mdRenderer) block(n *html.Node, prefix string) {
	r.ensureNL(2)
	if prefix != "" {
		r.writeRaw(prefix)
	}
	r.renderChildren(n)
	r.ensureNL(2)
}

func (r *mdRenderer) renderElement(n *html.Node) {
	tag := strings.ToLower(n.Data)
	switch tag {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(tag[1] - '0')
		r.block(n, strings.Repeat("#", level)+" ")
	case "p", "div", "section", "article", "main", "ul", "ol", "table",
		"figure", "figcaption", "dl", "dt", "dd", "details", "summary":
		if tag == "ul" || tag == "ol" {
			r.renderList(n, tag)
			return
		}
		if tag == "table" {
			r.renderTable(n)
			return
		}
		r.block(n, "")
	case "br":
		r.writeRaw("  \n")
	case "hr":
		r.ensureNL(2)
		r.writeRaw("---")
		r.ensureNL(2)
	case "blockquote":
		r.renderQuote(n)
	case "pre":
		r.renderPre(n)
	case "code":
		code := strings.TrimSpace(textContent(n))
		if code != "" {
			r.writeRaw("`" + code + "`")
		}
	case "a":
		r.renderLink(n)
	case "img":
		r.renderImage(n)
	case "strong", "b":
		r.wrapInline(n, "**")
	case "em", "i":
		r.wrapInline(n, "*")
	case "td", "th", "tr", "tbody", "thead", "tfoot":
		// 表格外的散落单元格:按普通文本处理
		r.renderChildren(n)
	default:
		r.renderChildren(n)
	}
}

// wrapInline 渲染行内强调元素。
func (r *mdRenderer) wrapInline(n *html.Node, mark string) {
	sub := &mdRenderer{base: r.base}
	sub.renderChildren(n)
	text := strings.TrimSpace(string(sub.out))
	if text == "" {
		return
	}
	r.writeRaw(mark + text + mark)
}

// renderList 渲染有序/无序列表(嵌套列表按子渲染结果自然缩进)。
func (r *mdRenderer) renderList(n *html.Node, tag string) {
	r.ensureNL(2)
	idx := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || !strings.EqualFold(c.Data, "li") {
			continue
		}
		idx++
		marker := "- "
		if tag == "ol" {
			marker = strconv.Itoa(idx) + ". "
		}
		sub := &mdRenderer{base: r.base}
		sub.renderChildren(c)
		lines := splitItemLines(collapseBlank(string(sub.out)))
		pad := strings.Repeat(" ", len(marker))
		for i, line := range lines {
			if i == 0 {
				r.writeRaw(marker + line)
			} else {
				r.writeRaw("\n" + pad + line)
			}
		}
		r.writeRaw("\n")
	}
	r.ensureNL(2)
}

// splitItemLines 去掉列表项内部的空行(空行会打断 Markdown 列表)。
func splitItemLines(text string) []string {
	out := make([]string, 0, 4)
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, strings.TrimRight(line, " "))
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

// renderQuote 渲染引用块(每行加 "> ")。
func (r *mdRenderer) renderQuote(n *html.Node) {
	sub := &mdRenderer{base: r.base}
	sub.renderChildren(n)
	text := collapseBlank(string(sub.out))
	r.ensureNL(2)
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			r.writeRaw(">\n")
			continue
		}
		r.writeRaw("> " + line + "\n")
	}
	r.ensureNL(2)
}

// renderPre 渲染代码块(围栏 + 语言标注)。
func (r *mdRenderer) renderPre(n *html.Node) {
	lang := codeLang(n)
	text := strings.TrimRight(textContent(n), "\n")
	r.ensureNL(2)
	r.writeRaw("```" + lang + "\n" + text + "\n```")
	r.ensureNL(2)
}

// codeLang 从 <pre><code class="language-xxx"> 里取语言标注。
func codeLang(pre *html.Node) string {
	var lang string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if lang != "" || n.Type != html.ElementNode || !strings.EqualFold(n.Data, "code") {
			for c := n.FirstChild; c != nil && lang == ""; c = c.NextSibling {
				walk(c)
			}
			return
		}
		for _, f := range strings.Fields(attr(n, "class")) {
			if strings.HasPrefix(f, "language-") {
				lang = strings.TrimPrefix(f, "language-")
			}
		}
	}
	walk(pre)
	return lang
}

// renderLink 渲染超链接 [文本](绝对地址)。
func (r *mdRenderer) renderLink(n *html.Node) {
	href := strings.TrimSpace(attr(n, "href"))
	sub := &mdRenderer{base: r.base}
	sub.renderChildren(n)
	text := collapseSpaces(string(sub.out))
	text = strings.TrimSpace(text)
	lower := strings.ToLower(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(lower, "javascript:") || lower == "void(0)" {
		if text != "" {
			r.writeText(text)
		}
		return
	}
	abs := r.resolve(href)
	if text == "" {
		text = abs
	}
	r.writeRaw("[" + strings.ReplaceAll(text, "\n", " ") + "](" + abs + ")")
}

// renderImage 渲染图片 ![alt](绝对地址)。
func (r *mdRenderer) renderImage(n *html.Node) {
	src := strings.TrimSpace(attr(n, "src"))
	if src == "" || strings.HasPrefix(strings.ToLower(src), "data:") {
		return
	}
	alt := strings.TrimSpace(attr(n, "alt"))
	if alt == "" {
		alt = "图片"
	}
	r.writeRaw("![" + alt + "](" + r.resolve(src) + ")")
}

// renderTable 渲染 Markdown 表格(第一行作表头)。
func (r *mdRenderer) renderTable(n *html.Node) {
	var rows [][]string
	var walkRows func(*html.Node)
	walkRows = func(node *html.Node) {
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			switch strings.ToLower(c.Data) {
			case "tr":
				var cells []string
				for cell := c.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type != html.ElementNode {
						continue
					}
					if t := strings.ToLower(cell.Data); t == "td" || t == "th" {
						cells = append(cells, cellText(cell))
					}
				}
				if len(cells) > 0 {
					rows = append(rows, cells)
				}
			case "thead", "tbody", "tfoot":
				walkRows(c)
			}
		}
	}
	walkRows(n)
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, row := range rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	r.ensureNL(2)
	writeCells := func(row []string) {
		for i := 0; i < cols; i++ {
			cell := ""
			if i < len(row) {
				cell = row[i]
			}
			r.writeRaw("| " + cell + " ")
		}
		r.writeRaw("|\n")
	}
	writeCells(rows[0])
	r.writeRaw("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, row := range rows[1:] {
		writeCells(row)
	}
	r.ensureNL(2)
}

// cellText 取单元格纯文本(压成单行、转义竖线)。
func cellText(cell *html.Node) string {
	sub := &mdRenderer{}
	sub.renderChildren(cell)
	text := collapseSpaces(string(sub.out))
	text = strings.ReplaceAll(strings.TrimSpace(text), "|", "\\|")
	return text
}

// resolve 把相对地址补全成绝对地址。
func (r *mdRenderer) resolve(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || r.base == nil {
		return ref
	}
	u, err := r.base.Parse(ref)
	if err != nil {
		return ref
	}
	return u.String()
}

/* ---------------- 小工具 ---------------- */

// attr 读元素属性(不存在返回空串)。
func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// collapseSpaces 折叠连续空白为单个空格;中文之间的换行不补空格。
func collapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pending := false
	var last rune
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' || r == '\u00a0' {
			pending = true
			continue
		}
		if pending && b.Len() > 0 && (!isCJK(last) || !isCJK(r)) {
			b.WriteByte(' ')
		}
		pending = false
		b.WriteRune(r)
		last = r
	}
	return b.String()
}

// isCJK 判断字符是否属于中日韩文字(用于判定期望不加空格的场景)。
func isCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF, // 中日韩统一表意文字
		r >= 0x3040 && r <= 0x30FF, // 日文假名
		r >= 0xAC00 && r <= 0xD7AF, // 韩文
		r >= 0x3000 && r <= 0x303F, // 中日韩标点
		r >= 0xFF00 && r <= 0xFFEF: // 全角字符
		return true
	}
	return false
}
