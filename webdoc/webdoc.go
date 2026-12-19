// Package webdoc 网页抓取与正文提取:把任意 URL 转成便于模型阅读的 Markdown 文本。
//
// 抓取分两个层次:
//   - HTTP 层:直接发请求并解析 HTML(快、省资源,覆盖大多数静态页面);
//   - 浏览器层:用本机 Edge/Chrome 起无头实例执行 JS 后再取 DOM(慢,但能拿到
//     SPA 渲染结果与反爬页面)。
//
// 上层用 Options.Mode 选择策略,auto 模式下按启发式自动回退。
package webdoc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
)

const (
	// DefaultMaxChars 默认输出 Markdown 字符上限(按 rune 计)。
	DefaultMaxChars = 12000
	// DefaultTimeout 一次抓取的总超时(含浏览器渲染)。
	DefaultTimeout = 45 * time.Second
	// maxBodyBytes 响应体读取上限,防止超大文件打爆内存。
	maxBodyBytes = 8 << 20
	// userAgent 浏览器 UA:大量站点会拒绝默认的 Go-http-client UA。
	userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// 抓取模式。
const (
	// ModeAuto 先 HTTP 直取,内容明显不足(或请求失败)时自动改用无头浏览器渲染。
	ModeAuto = "auto"
	// ModeHTTP 只用 HTTP 直取,不启动浏览器。
	ModeHTTP = "http"
	// ModeBrowser 直接用无头浏览器渲染(能执行 JS,较慢)。
	ModeBrowser = "browser"
)

// Options 一次抓取的参数。
type Options struct {
	// URL 目标地址;缺少协议时自动补 https://。
	URL string
	// MaxChars 输出字符上限(<=0 用 DefaultMaxChars;NoTruncate 为 true 时忽略)。
	MaxChars int
	// NoTruncate 为 true 时不按 MaxChars 截断正文(整页落盘场景用)。
	NoTruncate bool
	// Timeout 总超时(<=0 用 DefaultTimeout)。
	Timeout time.Duration
	// Mode 抓取模式:auto(默认)/ http / browser。
	Mode string
}

// Result 抓取结果。
type Result struct {
	// URL 重定向之后的最终地址。
	URL string `json:"url"`
	// Title 页面标题。
	Title string `json:"title"`
	// Markdown 正文(Markdown 文本,已按 MaxChars 截断)。
	Markdown string `json:"markdown"`
	// StatusCode HTTP 状态码(浏览器渲染时为导航响应状态)。
	StatusCode int `json:"statusCode"`
	// Truncated 正文是否因超过 MaxChars 被截断。
	Truncated bool `json:"truncated"`
	// Note 附加说明(降级原因、动态渲染提示等),可为空。
	Note string `json:"note,omitempty"`
}

// httpDoc 一次 HTTP 抓取的原始结果。
type httpDoc struct {
	status      int
	finalURL    string
	body        string
	contentType string
}

// httpClient 抓取用客户端。重定向上限由 Go 默认策略(10 次)控制。
var httpClient = &http.Client{Timeout: DefaultTimeout}

// Fetch 抓取 url 并返回 Markdown 正文。
//
// Mode=auto 的策略:先 HTTP 直取(快);若请求失败(含 4xx/5xx)、或解析出的正文
// 明显是「需要 JS 的空壳页」,则改用无头浏览器渲染后重取;浏览器不可用或失败时
// 回退到 HTTP 结果。
func Fetch(ctx context.Context, opts Options) (*Result, error) {
	target, err := normalizeURL(opts.URL)
	if err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	maxChars := opts.MaxChars
	if opts.NoTruncate {
		maxChars = int(^uint(0) >> 1) // 不截断:clipResult 的比较恒为假
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = ModeAuto
	}
	switch mode {
	case ModeAuto, ModeHTTP, ModeBrowser:
	default:
		return nil, fmt.Errorf("mode 只支持 auto/http/browser,收到 %q", opts.Mode)
	}

	// 浏览器模式:直接渲染
	if mode == ModeBrowser {
		return fetchViaBrowser(ctx, target, maxChars)
	}

	// HTTP 直取(单独更短的超时,给浏览器阶段留时间)
	httpCtx, cancelHTTP := context.WithTimeout(ctx, minDuration(timeout, httpOnlyTimeout))
	defer cancelHTTP()
	res, rawHTML, httpErr := fetchViaHTTP(httpCtx, target, maxChars)
	if mode == ModeHTTP {
		return res, httpErr
	}

	// auto:判断是否需要浏览器补抓
	need, reason := shouldRender(res, httpErr, rawHTML)
	if !need {
		return res, httpErr
	}
	browserRes, browserErr := fetchViaBrowser(ctx, target, maxChars)
	if browserErr == nil {
		if res != nil && res.Markdown != "" {
			browserRes.Note = strings.TrimSpace(browserRes.Note + "(" + reason + ")")
		}
		return browserRes, nil
	}
	// 浏览器失败:有 HTTP 结果就用它,否则报错
	if res != nil && res.Markdown != "" {
		res.Note = strings.TrimSpace(res.Note + " 浏览器渲染失败: " + browserErr.Error())
		return res, nil
	}
	if httpErr != nil {
		return nil, httpErr
	}
	return nil, browserErr
}

// httpOnlyTimeout 单独 HTTP 直取的超时上限。
const httpOnlyTimeout = 12 * time.Second

// fetchViaHTTP 只用 HTTP 抓取并转成 Markdown,同时返回原始 HTML(供 JS 渲染判定用)。
func fetchViaHTTP(ctx context.Context, target string, maxChars int) (*Result, string, error) {
	doc, err := httpFetch(ctx, target)
	if err != nil {
		return nil, "", err
	}
	if doc.status >= 400 {
		return nil, doc.body, fmt.Errorf("HTTP %d %s(%s)", doc.status, http.StatusText(doc.status), doc.finalURL)
	}
	title, markdown := docToMarkdown(doc)
	res := &Result{
		URL:        doc.finalURL,
		Title:      title,
		Markdown:   markdown,
		StatusCode: doc.status,
	}
	if dynamic, _ := shouldRender(res, nil, doc.body); dynamic {
		res.Note = "页面正文疑似由 JS 动态渲染,内容可能不完整(可用 mode=browser 重试)"
	}
	clipResult(res, maxChars)
	return res, doc.body, nil
}

// appShellRe 匹配「JS 挂载点」空容器,如 <div id="root"></div>、<div id="app"> </div>。
var appShellRe = regexp.MustCompile(`(?is)<(div|main|section)[^>]*(id|class)=["'][^"']*\b(root|app|__next|__nuxt|app-root|mount)\b[^"']*["'][^>]*>\s*</`)

// loadingHints 页面上出现这些提示通常意味着正文由 JS 加载。
var loadingHints = []string{
	"enable javascript", "requires javascript", "javascript is disabled",
	"请开启 javascript", "请启用javascript", "请启用 javascript",
	"正在加载", "加载中", "loading...", "loading…",
}

// shouldRender 判断 auto 模式下是否需要改用浏览器渲染,并给出中文原因。
// rawHTML 是 HTTP 直取到的原始 HTML,用于识别「JS 挂载点空壳」这类信号。
func shouldRender(res *Result, httpErr error, rawHTML string) (bool, string) {
	body := ""
	if res != nil {
		body = strings.TrimSpace(res.Markdown)
	}
	bodyLen := len([]rune(body))
	switch {
	case httpErr != nil:
		return true, "HTTP 直取失败"
	case res == nil || body == "":
		return true, "HTTP 直取无正文"
	case hasLoadingHint(body):
		return true, "页面提示需要 JS 或仍在加载"
	case bodyLen < 400 && appShellRe.MatchString(rawHTML):
		return true, "页面主体是 JS 挂载点(需渲染)"
	case bodyLen < 400 && len(rawHTML) > 20000:
		return true, "HTML 很大但正文过少(疑为 JS 渲染)"
	}
	return false, ""
}

// hasLoadingHint 检查正文里是否只有"加载中/需要 JS"之类的占位提示。
func hasLoadingHint(body string) bool {
	if body == "" {
		return false
	}
	lower := strings.ToLower(body)
	for _, hint := range loadingHints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

// minDuration 取较小值。
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// normalizeURL 补全协议并校验 scheme。
func normalizeURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("缺少 url")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("url 无效: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("只支持 http/https,收到 %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("url 缺少主机名: %s", raw)
	}
	return u.String(), nil
}

// httpFetch 发起一次 HTTP(GET)请求并按响应头/页面 meta 声明的编码转成 UTF-8。
func httpFetch(ctx context.Context, target string) (*httpDoc, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	setBrowserHeaders(req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// charset.NewReader 优先用 Content-Type 的 charset,其次嗅探页面 meta charset
	reader, err := charset.NewReader(io.LimitReader(resp.Body, maxBodyBytes), resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, fmt.Errorf("解码响应失败: %w", err)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	finalURL := target
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return &httpDoc{
		status:      resp.StatusCode,
		finalURL:    finalURL,
		body:        string(body),
		contentType: resp.Header.Get("Content-Type"),
	}, nil
}

// setBrowserHeaders 补齐浏览器常见请求头,降低被简单反爬拦截的概率。
func setBrowserHeaders(req *http.Request) {
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
}

// clipResult 按字符上限截断正文并给出续取提示。
func clipResult(res *Result, maxChars int) {
	if maxChars <= 0 {
		maxChars = DefaultMaxChars
	}
	r := []rune(res.Markdown)
	if len(r) <= maxChars {
		return
	}
	res.Markdown = strings.TrimRight(string(r[:maxChars]), " \n") +
		"\n\n…(正文已截断,可提高 maxChars 或读取页面更多分节)"
	res.Truncated = true
}
