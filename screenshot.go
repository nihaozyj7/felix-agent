package main

/* ================= 内置工具 screenshot:给 AI 做视觉自检的截图能力 =================
 *
 * 用途不是「抓网页图片」,而是让模型在改完前端后**真的看到**渲染结果:
 * 以前它只能自己写 PowerShell 调 Edge --screenshot,每次都要踩一遍
 * (headless=new 不产文件、%TEMP% 之外的路径静默失败、--dump-dom 无输出……),
 * 调试脚本的时间远超验证本身。本工具把这些坑固化成工程实现:一次调用完成
 * 「按视口渲染 → 截图 → 落盘 → 看图 → 回文字结论」。
 *
 * 双模(说明与参数按当前模型能力动态渲染,与 view_image 同构):
 *   - 当前模型支持图片输入 → 截图作为 vision part 附加进本轮上下文,模型自己看;
 *   - 不支持(如默认的纯文本模型)→ 把图交给设置里的「读图模型」代看,
 *     把视觉结论回填成文字。这一分支不做,工具在默认配置下等于不可用。
 *
 * 落盘位置:%AppData%\Felix\attachments\<对话id>\(见 attachments.go)。
 * 不写 temp:temp 下的文件会被保留期清扫,而历史消息里只留路径,清掉就是死链。
 */

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"felix/agent"
	"felix/webdoc"
)

const (
	// screenshotMaxViewports 一次调用最多拍几个视口:与单轮附图上限对齐,
	// 超出的部分模型自己也看不到,不如直接拒绝并提示分批。
	screenshotMaxViewports = agent.MaxAttachedImages
	// screenshotDefaultPrompt 未传 prompt 时给读图模型的检查清单(%s 替换为视口描述)。
	screenshotDefaultPrompt = "这是网页截图(视口 %s)。请只报告视觉问题:" +
		"元素是否重叠或错位、内容是否横向溢出、文字是否被截断或遮挡、图片或图标是否加载失败;" +
		"没有发现问题就回答「布局正常」。"
)

// shotViewportArg 工具参数里的视口(width/height 是 CSS 像素,决定响应式断点)。
type shotViewportArg struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	DPR    float64 `json:"dpr"`
	Mobile bool    `json:"mobile"`
}

func init() {
	registerTool(&Tool{
		Name:        "screenshot",
		Description: screenshotDescSelf,
		ReadOnly:    true,
		Schema:      screenshotSchema(false),
		Dynamic: func(v agent.ToolView) (string, json.RawMessage) {
			if v.VisionCapable {
				return screenshotDescSelf, screenshotSchema(false)
			}
			if v.HelperModel != "" {
				return screenshotDescHelperPrefix + v.HelperModel + screenshotDescHelperSuffix, screenshotSchema(true)
			}
			return screenshotDescNoHelper, screenshotSchema(true)
		},
		Handler: runScreenshot,
	})
}

/* 三种能力视图下的说明:只说「调用后发生什么 + 参数」,
 * 「什么时候该用、别自己写脚本」属于 system prompt 的 tool_guide 片段。 */
const (
	// screenshotDescWhat 三种视图共用的能力描述。
	screenshotDescWhat = "把页面渲染后截图(无头浏览器),用于视觉自检:确认布局、样式、响应式断点是否真的符合预期。"
	// screenshotDescArgs 三种视图共用的参数说明。
	screenshotDescArgs = "参数(三选一):url 页面地址(http/https);path 本地文件或目录(目录取其中 index.html,如 dist/index.html);" +
		"html 内联 HTML 片段(配 baseDir 指定相对资源基准目录)。" +
		"viewports 视口列表,每项 {width,height,dpr,mobile}:width/height 是 CSS 像素(决定响应式断点),dpr 只影响清晰度;" +
		"不传则按 1440×900 截一张,最多 4 个。"
	screenshotDescSelf = screenshotDescWhat +
		"调用后截图会作为视觉输入附加到本轮上下文,由你直接查看。" + screenshotDescArgs
	screenshotDescHelperPrefix = screenshotDescWhat +
		"当前模型不支持图片输入,截图会交给读图模型("
	screenshotDescHelperSuffix = ")代看,返回它的文字结论。" + screenshotDescArgs +
		"prompt:你想确认的视觉问题(必填)。"
	screenshotDescNoHelper = screenshotDescWhat +
		"但当前模型不支持图片输入且尚未配置读图模型,调用会失败。" +
		"请提示用户在「设置 → 模型」里指定读图模型;在此之前不要调用本工具。"
)

// screenshotSchema 返回参数 schema:需要 prompt 时(读图模型代看)列为必填。
//
// url / path / html 三选一,JSON Schema 表达不了「至少一个」,所以 required 里
// 不列它们,由 runScreenshot 在代码里校验(缺了会明确报「缺少目标」)。
func screenshotSchema(needPrompt bool) json.RawMessage {
	promptPart := ""
	required := `[]`
	if needPrompt {
		promptPart = `,
			"prompt": { "type": "string", "description": "你想确认的视觉问题(必填,如「检查导航栏是否换行、有无横向溢出」)" }`
		required = `["prompt"]`
	}
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": { "type": "string", "description": "页面地址(http/https),如 http://localhost:5173。与 path、html 三选一" },
			"path": { "type": "string", "description": "本地文件或目录(目录取其 index.html),相对路径锚定当前工作区。与 url、html 三选一" },
			"html": { "type": "string", "description": "内联 HTML 片段,免落文件地验证单个组件或样式。与 url、path 三选一" },
			"baseDir": { "type": "string", "description": "可选:仅 html 用,片段内相对资源(样式/图片)的基准目录,默认当前工作区" },
			"viewports": {
				"type": "array",
				"description": "可选:要截的视口列表(最多 4 个)。不传则按 1440×900 截一张。",
				"items": {
					"type": "object",
					"properties": {
						"width": { "type": "number", "description": "CSS 像素宽(决定响应式断点),常用 375 / 768 / 1280 / 1440" },
						"height": { "type": "number", "description": "CSS 像素高,常用 812 / 800 / 900" },
						"dpr": { "type": "number", "description": "设备像素比,默认 1;想看清晰细节用 2(输出像素 = CSS × dpr)" },
						"mobile": { "type": "boolean", "description": "是否模拟移动端(同时启用触摸模拟;页面需声明 viewport meta 才按 device-width 布局)" }
					}
				}
			},
			"fullPage": { "type": "boolean", "description": "可选:截整页(含首屏以下内容),默认只截首屏。整页图很高,细节会被视觉通道压缩,确认「有没有内容缺失」用它、查细节用默认截图" },
			"maxHeight": { "type": "number", "description": "可选:仅 fullPage 用,整页高度上限(CSS 像素),默认 8000;超出部分会被裁掉并在结果里注明" }` + promptPart + `
		},
		"required": ` + required + `
	}`)
}

// runScreenshot 工具入口。
func runScreenshot(ctx context.Context, args json.RawMessage) (string, error) {
	var p screenshotParams
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	target, note, cleanup, err := screenshotTarget(ctx, p)
	if err != nil {
		return "", err
	}
	defer cleanup()
	vps, dropped := clampViewportArgs(p.Viewports)

	res, err := webdoc.Screenshot(ctx, webdoc.ShotOptions{
		URL:       target,
		Viewports: vps,
		FullPage:  p.FullPage,
		MaxHeight: p.MaxHeight,
	})
	if err != nil {
		return "", err
	}
	if note != "" {
		res.Note = strings.TrimSpace(res.Note + " " + note)
	}

	saved, err := saveShots(ctx, res)
	if err != nil {
		return "", err
	}
	review := reviewShots(ctx, saved, p.Prompt)
	return formatScreenshotResult(res, saved, review, dropped), nil
}

// clampViewportArgs 把调用参数转成 webdoc 视口并施加数量上限,返回被丢弃的个数。
// 上限与单轮附图上限同口径:模型看不到的图截了也没用,不如直接告知分批。
func clampViewportArgs(args []shotViewportArg) ([]webdoc.Viewport, int) {
	vps := make([]webdoc.Viewport, 0, len(args))
	for _, vp := range args {
		vps = append(vps, webdoc.ClampViewport(webdoc.Viewport{
			Width: vp.Width, Height: vp.Height, DPR: vp.DPR, Mobile: vp.Mobile,
		}))
	}
	dropped := 0
	if len(vps) > screenshotMaxViewports {
		dropped = len(vps) - screenshotMaxViewports
		vps = vps[:screenshotMaxViewports]
	}
	return vps, dropped
}

// screenshotParams screenshot 工具的入参(url / path / html 三选一)。
type screenshotParams struct {
	URL       string            `json:"url"`
	Path      string            `json:"path"`
	HTML      string            `json:"html"`
	BaseDir   string            `json:"baseDir"`
	Viewports []shotViewportArg `json:"viewports"`
	FullPage  bool              `json:"fullPage"`
	MaxHeight int               `json:"maxHeight"`
	Prompt    string            `json:"prompt"`
}

// screenshotTarget 解析截图目标,返回可导航的地址、附加说明与清理函数。
// 三个入口覆盖的场景:远程/本地 dev server 地址、构建产物文件(最高频)、
// 单个组件或 CSS 片段的即席验证(不落文件)。
func screenshotTarget(ctx context.Context, p screenshotParams) (target, note string, cleanup func(), err error) {
	noop := func() {}
	switch {
	case strings.TrimSpace(p.URL) != "":
		u, err := screenshotTargetURL(p.URL)
		return u, "", noop, err
	case strings.TrimSpace(p.Path) != "":
		file, err := screenshotLocalFile(ctx, p.Path)
		if err != nil {
			return "", "", noop, err
		}
		return fileURL(file), "", noop, nil
	case strings.TrimSpace(p.HTML) != "":
		u, cleanup, err := screenshotHTMLTemp(ctx, p.HTML, p.BaseDir)
		return u, "html 片段已渲染为临时页面(该地址只在本次截图有效)", cleanup, err
	}
	return "", "", noop, fmt.Errorf("缺少目标:请提供 url(页面地址)、path(本地文件或目录)或 html(内联片段)之一")
}

// screenshotLocalFile 把 path 解析成可直接打开的本地文件。
// 工作区外的目标必须先经用户确认(引擎据 outsideWriteTarget 弹确认条),
// 这里在未授权时报错兜底,避免确认机制失效时静默放行。
func screenshotLocalFile(ctx context.Context, raw string) (string, error) {
	full, err := resolveInWorkspace(ctx, raw)
	if err != nil {
		return "", err
	}
	ws := ctxWorkspace(ctx)
	if ws != "" && targetEscapesWorkspace(ws, full) && !agent.OutsideWriteApproved(ctx) {
		return "", fmt.Errorf("%s 在当前对话工作区之外:截图前需要你确认一次"+
			"(在确认条里允许本次调用即可)", full)
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", fmt.Errorf("找不到 %s: %w", raw, err)
	}
	if info.IsDir() {
		// 传目录时按静态站点约定取 index.html
		index := filepath.Join(full, "index.html")
		if _, serr := os.Stat(index); serr != nil {
			return "", fmt.Errorf("%s 是目录且其中没有 index.html,请直接指定要截图的文件", raw)
		}
		full = index
	}
	return full, nil
}

// screenshotHTMLTemp 把内联 HTML 片段写成临时页面并返回 file:// 地址。
// 不直接用 Page.setDocumentContent:那样没有 base URL,页面里的相对路径资源
// (样式、脚本、图片)全部失效,截出来是一张无样式的裸 HTML。
func screenshotHTMLTemp(ctx context.Context, frag, baseDir string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "felix-shot-")
	if err != nil {
		return "", nil, fmt.Errorf("创建临时页面目录失败: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	page := filepath.Join(dir, "page.html")
	content := wrapHTMLFragment(frag, htmlBaseDir(ctx, baseDir))
	if err := os.WriteFile(page, []byte(content), 0o644); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("写入临时页面失败: %w", err)
	}
	return fileURL(page), cleanup, nil
}

// htmlBaseDir 返回 base 标签用的目录地址:片段里的相对资源按它解析。
// 默认取当前对话工作区(片段常是从工作区里复制出来的)。
func htmlBaseDir(ctx context.Context, baseDir string) string {
	dir := strings.TrimSpace(baseDir)
	if dir == "" {
		dir = ctxWorkspace(ctx)
	}
	if dir == "" {
		return ""
	}
	abs, err := resolveInWorkspace(ctx, dir)
	if err != nil {
		return ""
	}
	if info, serr := os.Stat(abs); serr != nil || !info.IsDir() {
		abs = filepath.Dir(abs)
	}
	return fileURL(abs) + "/"
}

// wrapHTMLFragment 补全 HTML 骨架并注入 base 标签(透明地把相对路径接回去)。
func wrapHTMLFragment(frag, baseHref string) string {
	lower := strings.ToLower(frag)
	if strings.Contains(lower, "<html") {
		return injectBaseTag(frag, baseHref)
	}
	head := ""
	if baseHref != "" {
		head = `<base href="` + baseHref + `">`
	}
	return `<!doctype html><html><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width, initial-scale=1">` + head +
		`</head><body>` + frag + `</body></html>`
}

// injectBaseTag 把 base 标签插到 <head>(或 <html>)开标签之后。
func injectBaseTag(doc, baseHref string) string {
	if baseHref == "" {
		return doc
	}
	tag := `<base href="` + baseHref + `">`
	lower := strings.ToLower(doc)
	for _, anchor := range []string{"<head", "<html"} {
		if i := strings.Index(lower, anchor); i >= 0 {
			if j := strings.IndexByte(doc[i:], '>'); j >= 0 {
				pos := i + j + 1
				return doc[:pos] + tag + doc[pos:]
			}
		}
	}
	return tag + doc
}

// fileURL 把本地绝对路径转成 file:// 地址(空格与中文会被正确转义)。
func fileURL(abs string) string {
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// savedShot 已落盘的一张截图。
type savedShot struct {
	Path  string
	Name  string // 给模型看的短名(工作区相对路径或绝对路径)
	Shot  webdoc.Shot
	Label string // 视口描述,如「375×812 dpr2 mobile」
}

// saveShots 把截图写到对话附件目录,返回落盘信息。
func saveShots(ctx context.Context, res *webdoc.ShotResult) ([]savedShot, error) {
	dir, err := attachmentDir(agent.ConvId(ctx))
	if err != nil {
		return nil, fmt.Errorf("截图落盘失败: %w", err)
	}
	out := make([]savedShot, 0, len(res.Shots))
	for _, shot := range res.Shots {
		full := uniqueFilePath(dir, shotFileName(res.URL, shot))
		if err := os.WriteFile(full, shot.Data, 0o644); err != nil {
			return nil, fmt.Errorf("保存截图失败: %w", err)
		}
		out = append(out, savedShot{
			Path:  full,
			Name:  relToWorkspace(ctx, full),
			Shot:  shot,
			Label: viewportLabel(shot.Viewport),
		})
	}
	return out, nil
}

// shotFileName 生成截图文件名:host-宽x高.png(同一次调用内不同视口天然不重名)。
func shotFileName(pageURL string, shot webdoc.Shot) string {
	ext := ".png"
	if strings.EqualFold(shot.Mime, "image/jpeg") {
		ext = ".jpg"
	}
	return fmt.Sprintf("%s-%dx%d%s", urlHostLabel(pageURL), shot.Viewport.Width, shot.Viewport.Height, ext)
}

// urlHostLabel 从地址里取一段可读前缀(file:// 取文件名主体,其余取域名)。
func urlHostLabel(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "page"
	}
	if strings.EqualFold(u.Scheme, "file") {
		// Windows 的 file URL 形如 /C:/a/b/index.html,用 path 包按斜杠切
		base := path.Base(u.Path)
		stem := strings.TrimSuffix(base, path.Ext(base))
		if stem != "" && stem != "." && stem != "/" {
			return sanitizeFileName(stem)
		}
		return "local"
	}
	host := u.Hostname()
	if host == "" {
		return "page"
	}
	// 带上端口,便于区分 localhost:5173 / :5174 两个 dev server
	if port := u.Port(); port != "" {
		host += "-" + port
	}
	return sanitizeFileName(host)
}

// viewportLabel 视口的可读描述。
func viewportLabel(vp webdoc.Viewport) string {
	label := fmt.Sprintf("%d×%d", vp.Width, vp.Height)
	if vp.DPR > 1 {
		label += fmt.Sprintf(" dpr%g", vp.DPR)
	}
	if vp.Mobile {
		label += " mobile"
	}
	return label
}

// reviewShots 让本轮模型看到截图:能读图就附图,否则交给读图模型代看并回结论。
func reviewShots(ctx context.Context, saved []savedShot, prompt string) string {
	if len(saved) == 0 {
		return ""
	}
	if agent.VisionCapable(ctx) {
		attached := 0
		for _, s := range saved {
			img, err := prepareViewImage(s.Path)
			if err != nil {
				continue
			}
			if !agent.AttachImage(ctx, agent.VisionImage{DataURI: img.DataURI, Name: s.Name}) {
				break // 达到单轮附图上限,剩下的下轮再看
			}
			attached++
		}
		if attached == 0 {
			return fmt.Sprintf("\n本轮附图已达上限(最多 %d 张),截图未附加到上下文;"+
				"请先用文件路径的截图查看,或下一轮再截。", agent.MaxAttachedImages)
		}
		return fmt.Sprintf("\n已把 %d 张截图附加到你的上下文(本轮可见),请直接查看图片内容。", attached)
	}

	host := agent.HostFrom(ctx)
	if host == nil {
		return "\n(当前不支持图片输入,且读图能力不可用,截图已落盘但无法自动查看:" +
			"可让用户直接打开文件,或配置读图模型后重试)"
	}
	prompt = strings.TrimSpace(prompt)
	var b strings.Builder
	seen := 0
	for _, s := range saved {
		img, err := prepareViewImage(s.Path)
		if err != nil {
			fmt.Fprintf(&b, "\n- %s: 无法读取截图(%v)", s.Label, err)
			continue
		}
		q := prompt
		if q == "" {
			q = strings.ReplaceAll(screenshotDefaultPrompt, "%s", s.Label)
		}
		desc, derr := host.VisionDescribe(ctx, img.DataURI, q)
		if derr != nil {
			fmt.Fprintf(&b, "\n- %s: 读图失败(%v)", s.Label, derr)
			continue
		}
		seen++
		fmt.Fprintf(&b, "\n- %s: %s", s.Label, desc)
	}
	if seen == 0 {
		return "\n(读图模型没能给出任何结论,截图已落盘,可用文件路径直接打开查看)"
	}
	return "\n读图模型看到的画面(按视口):" + b.String()
}

// formatScreenshotResult 拼装给模型看的结果文本(状态 + 每张的尺寸与路径 + 看图结论)。
func formatScreenshotResult(res *webdoc.ShotResult, saved []savedShot, review string, droppedViewports int) string {
	var b strings.Builder
	if res.Title != "" {
		fmt.Fprintf(&b, "标题: %s\n", res.Title)
	}
	fmt.Fprintf(&b, "地址: %s\n", res.URL)
	fmt.Fprintf(&b, "截图: %d 张\n", len(saved))
	for _, s := range saved {
		fmt.Fprintf(&b, "- %s: 图片 %d×%d 像素,文件 %s", s.Label, s.Shot.PixelW, s.Shot.PixelH, s.Name)
		if s.Shot.Truncated {
			b.WriteString("(已按 maxHeight 截断)")
		}
		if s.Shot.Overflow {
			b.WriteString("(该视口下文档比屏幕宽,存在横向溢出/滚动条)")
		}
		b.WriteString("\n")
	}
	if droppedViewports > 0 {
		fmt.Fprintf(&b, "说明: 视口超过 %d 个,已忽略最后 %d 个,请分批截图\n", screenshotMaxViewports, droppedViewports)
	}
	if note := strings.TrimSpace(res.Note); note != "" {
		fmt.Fprintf(&b, "说明: %s\n", note)
	}
	b.WriteString(review)
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// screenshotTargetURL 解析并校验截图目标地址。
func screenshotTargetURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("缺少 url")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("url 无效: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "file":
	default:
		return "", fmt.Errorf("只支持 http/https/file 地址,收到 %q", u.Scheme)
	}
	return u.String(), nil
}
