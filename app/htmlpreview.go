package main

import (
	"encoding/base64"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

/* ================= HTML 附件预览:相对资源内联 =================
 *
 * 预览 HTML 附件时,若 iframe 只加载 HTML 原文(about:srcdoc 没有文件基址),
 * 或顶层加载 http 地址在 Wails 环境下不可靠,页面里 `./style.css`、`game.js`
 * 等相对资源都拿不到 → 白屏。
 *
 * 这里采用最稳的方案:预览前由 Go 端把 HTML 里的相对资源直接**内联**进文档
 * —— <script src> 内联为 <script>、<link stylesheet> 内联为 <style>、
 * <img src>/css url() 转 data URI。前端用 srcDoc 渲染,不依赖 http 服务,
 * 不受目录层级影响(HTML 在根目录还是子目录都一样)。
 */

var (
	reScriptSrc = regexp.MustCompile(`(?is)<script[^>]*\bsrc\s*=\s*["']([^"']+)["'][^>]*>\s*</script>`)
	reLinkCss   = regexp.MustCompile(`(?is)<link[^>]*\brel\s*=\s*["']?stylesheet["']?[^>]*\bhref\s*=\s*["']([^"']+)["'][^>]*/?>`)
	reImgSrc    = regexp.MustCompile(`(?is)<img([^>]*)\bsrc\s*=\s*["']([^"']+)["']([^>]*)>`)
	reCSSUrl    = regexp.MustCompile(`url\(\s*['"]?([^'")]+)['"]?\s*\)`)
)

const (
	htmlPreviewMax = 12 << 20 // HTML 主文档上限,独立于内联资源
	inlineTextMax  = 1 << 20  // script/css 单资源内联上限 1MB
	inlineImgMax   = 10 << 20 // 图片 data URI 单资源上限 10MB
	inlineTotalMax = 32 << 20 // 一次预览的累计内联上限 32MB(base64 后的字节数)
)

/* inlineBudget 一次内联操作的累计预算。
 *
 * 只有单资源上限是不够的:20 张 8MB 的图 base64 后约 213MB,叠加 4 趟重建与
 * Wails JSON 序列化,整串作为 srcDoc 进 WebView2 会让界面长时间卡死甚至崩掉
 * 渲染进程。这里按「真正写进文档的字节数」累计(文本按原文、图片按 base64 后
 * 长度),用尽后停止继续内联、保留剩余资源的原引用,并在文档里留一条可读提示。 */
type inlineBudget struct {
	used int // 已占用的字节数
	skip int // 因超限而保留原引用的资源数
}

// add 申请 n 字节预算;返回 false 表示预算不足,调用方应保留原引用。
// 超限一次后 used 不再增长,后续资源会持续返回 false(即「停止继续内联」)。
func (b *inlineBudget) add(n int) bool {
	if b.used+n > inlineTotalMax {
		b.skip++
		return false
	}
	b.used += n
	return true
}

// isRelURL 判断资源引用是否为"相对路径"(需要解析/内联)。
// http(s)/data/blob/about/# 锚点、协议相对 // 均保持原样。
func isRelURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return false
	}
	for _, p := range []string{"http://", "https://", "data:", "blob:", "about:", "javascript:", "//", "#", "mailto:", "tel:"} {
		if strings.HasPrefix(u, p) {
			return false
		}
	}
	return true
}

// inlineResolver 一次「把 HTML 的相对资源内联」操作的解析上下文。
//
// 存在的理由只有性能:resolveRel 里那句 filepath.EvalSymlinks 在 Windows 上要逐级
// 打开目录取最终路径,单次约 0.45ms;一次预览里几百个资源几乎都落在同一个(或几个)
// 目录里,于是 400 张图 = 400 次相同目录的 EvalSymlinks = 180ms,占了整个内联耗时的
// 八成(实测 0.34MB / 400 img:总体 235ms,其中路径校验 185ms、读写与正则只占 50ms)。
// 目录校验结果按目录缓存后,同目录资源只剩一次 EvalSymlinks + 每文件一次 Lstat。
type inlineResolver struct {
	ws  string
	dir string
	// dirAllowed 已校验目录 → 是否允许(在工作区内、且真实路径未逃逸)
	dirAllowed map[string]bool
}

// newInlineResolver 创建一次内联操作的解析上下文(dir 是 HTML 所在目录)。
func newInlineResolver(ws, dir string) *inlineResolver {
	return &inlineResolver{ws: ws, dir: dir, dirAllowed: make(map[string]bool, 4)}
}

// resolveRel 把相对引用解析为磁盘文件(以 HTML 所在目录为基)。
// 用 ws 做工作区边界校验,拒绝 ../ 逃逸到工作区外(防止把
// settings.json、.ssh 等敏感文件内容内联进预览 DOM)。
func resolveRel(ws, dir, rel string) (string, bool) {
	return newInlineResolver(ws, dir).resolve(rel)
}

// resolve 同 resolveRel,只是目录级的安全校验复用本次内联的缓存。
func (r *inlineResolver) resolve(rel string) (string, bool) {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "./")
	rel = strings.TrimPrefix(rel, "/") // 根相对也按目录基解析
	full := filepath.Clean(filepath.Join(r.dir, filepath.FromSlash(rel)))
	if r.ws != "" && !pathInWorkspace(r.ws, full) {
		return "", false
	}
	// 中间目录链经符号链接指向工作区外 → 拒绝(与写入侧 secureWriteTarget 对称)
	if !r.dirAllowedReal(filepath.Dir(full)) {
		return "", false
	}
	info, err := os.Lstat(full)
	if err != nil || info.IsDir() {
		return "", false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", false // 拒绝符号链接,防指向工作区外的读取
	}
	// junction/其他 reparse point 在 Windows 上不置 ModeSymlink,用 Readlink 兜底
	if _, lerr := os.Readlink(full); lerr == nil {
		return "", false
	}
	return full, true
}

// dirAllowedReal 判断 dir 的真实路径是否仍在工作区内,结果按目录缓存。
// EvalSymlinks 失败时按放行处理(与旧实现一致:读不到真实路径不阻断预览)。
func (r *inlineResolver) dirAllowedReal(dir string) bool {
	if ok, hit := r.dirAllowed[dir]; hit {
		return ok
	}
	ok := true
	if r.ws != "" {
		// EvalSymlinks 不解析 Windows junction,必须复用 resolveRealPath
		// (EvalSymlinks + 逐级 Readlink 展开),否则 junction 目录会被当成工作区内。
		if real, err := resolveRealPath(dir); err == nil {
			ok = realPathInWorkspace(r.ws, real)
		} else {
			ok = false // fail-closed:真实路径解析失败不放行
		}
	}
	r.dirAllowed[dir] = ok
	return ok
}

// fileDataURI 把文件读成 data URI(base64);超出单资源上限或累计预算时返回 false。
func fileDataURI(r *inlineResolver, rel string, budget *inlineBudget) (string, bool) {
	full, ok := r.resolve(rel)
	if !ok {
		return "", false
	}
	info, err := os.Stat(full)
	if err != nil || info.Size() > inlineImgMax {
		return "", false
	}
	// 先按 base64 后的长度申请预算,预算不足就不读文件(避免把几十 MB 读进内存才发现超限)。
	// 申请成功但随后读取失败时预算不退还:偏保守,不会让输出越过上限。
	if !budget.add(base64.StdEncoding.EncodedLen(int(info.Size()))) {
		return "", false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", false
	}
	m := mime.TypeByExtension(strings.ToLower(filepath.Ext(full)))
	if m == "" {
		m = "application/octet-stream"
	}
	return "data:" + m + ";base64," + base64.StdEncoding.EncodeToString(data), true
}

// readInlineText 读入可内联的文本资源(script/css);超出单资源上限或累计预算时返回 false。
func readInlineText(r *inlineResolver, rel string, budget *inlineBudget) (string, bool) {
	full, ok := r.resolve(rel)
	if !ok {
		return "", false
	}
	info, err := os.Stat(full)
	if err != nil || info.Size() > inlineTextMax {
		return "", false
	}
	if !budget.add(int(info.Size())) {
		return "", false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// insertInlineNotice 在文档里放一条可见提示(内联预算用尽时调用)。
// 超限后剩余相对资源保留原引用,而 srcDoc 没有文件基址 → 资源加载不到,
// 用户需要知道「是预览降级,不是页面本身坏了」。提示用内联样式,不依赖外部 CSS。
func insertInlineNotice(html string, budget *inlineBudget) string {
	notice := fmt.Sprintf(`<div style="position:sticky;top:0;z-index:2147483647;padding:8px 12px;`+
		`background:#8a4b00;color:#fff;font:14px/1.5 system-ui,sans-serif">`+
		`预览提示:相对资源内联累计超过 %dMB 上限,已停止继续内联;%d 处资源保留原引用,页面可能显示不全。</div>`,
		inlineTotalMax>>20, budget.skip)
	// 优先插在 </body> 前(尽量落在可渲染区域),没有 body 就放到文档最前
	if i := strings.LastIndex(strings.ToLower(html), "</body>"); i >= 0 {
		return html[:i] + notice + html[i:]
	}
	return notice + html
}

// inlineHtmlAssets 把 html 里的相对资源内联,返回可独立渲染的完整文档。
// dir 是 HTML 文件所在目录(相对引用以此为准)。
func inlineHtmlAssets(html, ws, dir string) string {
	res := newInlineResolver(ws, dir)
	budget := &inlineBudget{}
	// <script src="rel"></script> → <script>内容</script>
	html = reScriptSrc.ReplaceAllStringFunc(html, func(m string) string {
		sub := reScriptSrc.FindStringSubmatch(m)
		rel := sub[1]
		if !isRelURL(rel) {
			return m
		}
		content, ok := readInlineText(res, rel, budget)
		if !ok {
			return m // 读不到/超上限/预算用尽 → 保留原引用
		}
		return "<script>\n" + content + "\n</script>"
	})
	// <link rel="stylesheet" href="rel"> → <style>内容</style>
	html = reLinkCss.ReplaceAllStringFunc(html, func(m string) string {
		sub := reLinkCss.FindStringSubmatch(m)
		rel := sub[1]
		if !isRelURL(rel) {
			return m
		}
		content, ok := readInlineText(res, rel, budget)
		if !ok {
			return m
		}
		return "<style>\n" + content + "\n</style>"
	})
	// <img src="rel"> → <img src="data:...">
	html = reImgSrc.ReplaceAllStringFunc(html, func(m string) string {
		sub := reImgSrc.FindStringSubmatch(m)
		rel := sub[2]
		if !isRelURL(rel) {
			return m
		}
		data, ok := fileDataURI(res, rel, budget)
		if !ok {
			return m
		}
		return "<img" + sub[1] + " src=\"" + data + "\"" + sub[3] + ">"
	})
	// css url(rel) → url(data:...) (覆盖 <style> 与 style 属性内的 url)
	html = reCSSUrl.ReplaceAllStringFunc(html, func(m string) string {
		sub := reCSSUrl.FindStringSubmatch(m)
		rel := sub[1]
		if !isRelURL(rel) {
			return m
		}
		data, ok := fileDataURI(res, rel, budget)
		if !ok {
			return m
		}
		return "url(\"" + data + "\")"
	})
	if budget.skip > 0 {
		html = insertInlineNotice(html, budget)
	}
	return html
}

// ReadInlineHtml 读取附件 HTML 并把相对资源内联,返回可直接 srcDoc 渲染的文档。
// 工作区内文件以工作区为内联边界;交付卡片上的工作区外文件(用户自己磁盘上的
// 成果物,如桌面上的报告页)也允许只读预览,此时内联边界收窄为该文件所在目录,
// 相对资源不得越出该目录。超大或读取失败返回 error。
func (a *App) ReadInlineHtml(convId, path string) HtmlReadResult {
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return HtmlReadResult{Error: "工作区不可用"}
	}
	src, err := filepath.Abs(path)
	if err != nil {
		return HtmlReadResult{Error: err.Error()}
	}
	boundary := ws
	if !pathInWorkspace(ws, src) {
		// 工作区外:允许预览,但把内联边界从工作区收窄到文件所在目录,
		// 避免 ../ 把上级目录的敏感文件(settings.json、.ssh 等)内联进预览 DOM。
		boundary = filepath.Dir(src)
	}
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return HtmlReadResult{Error: "文件不可读"}
	}
	if info.Size() > htmlPreviewMax {
		return HtmlReadResult{Error: "HTML 文件超过 12MB,无法预览"}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return HtmlReadResult{Error: err.Error()}
	}
	return HtmlReadResult{Content: inlineHtmlAssets(string(data), boundary, filepath.Dir(src))}
}

// HtmlReadResult ReadInlineHtml 的返回结构。
type HtmlReadResult struct {
	Content string `json:"content"`
	Error   string `json:"error"`
}
