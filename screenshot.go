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
		Name: "screenshot",
		Description: "把页面渲染后截图(无头浏览器),用于**视觉自检**:确认布局、样式、响应式断点是否真的符合预期。" +
			"参数 url:页面地址;viewports:要截的视口列表(如 375 与 1280 对比响应式)。" +
			"截图会落盘并附加到你的上下文,由你直接查看。",
		ReadOnly: true,
		Schema:   screenshotSchema(false),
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

// 三种能力视图下的说明(只讲「调用后发生什么」与参数,「什么时候该用」归 tool_guide)。
const (
	screenshotDescSelf = "把页面渲染后截图(无头浏览器),用于视觉自检:确认布局、样式、响应式断点是否真的符合预期。" +
		"调用后截图会作为视觉输入附加到本轮上下文,由你直接查看。" +
		"参数 url:页面地址(http/https);viewports:视口列表,每项 {width,height,dpr,mobile}," +
		"width/height 是 CSS 像素(决定响应式断点),dpr 只影响清晰度;不传则按 1440×900 截一张。" +
		"多视口可在一轮内一次拍完(如 375/768/1280 对比)。"
	screenshotDescHelperPrefix = "把页面渲染后截图(无头浏览器),用于视觉自检:确认布局、样式、响应式断点是否真的符合预期。" +
		"当前模型不支持图片输入,截图会交给读图模型("
	screenshotDescHelperSuffix = ")代看,返回它的文字结论。" +
		"参数 url:页面地址(http/https);viewports:视口列表,每项 {width,height,dpr,mobile}," +
		"width/height 是 CSS 像素(决定响应式断点),dpr 只影响清晰度;prompt:你想确认的视觉问题(必填)。"
	screenshotDescNoHelper = "把页面渲染后截图(无头浏览器),但当前模型不支持图片输入且尚未配置读图模型,调用会失败。" +
		"请提示用户在「设置 → 模型」里指定读图模型;在此之前不要调用本工具。"
)

// screenshotSchema 返回参数 schema:需要 prompt 时(读图模型代看)列为必填。
func screenshotSchema(needPrompt bool) json.RawMessage {
	required := `"required": ["url"]`
	props := `{
		"type": "object",
		"properties": {
			"url": { "type": "string", "description": "页面地址,如 http://localhost:5173 或 https://example.com" },
			"viewports": {
				"type": "array",
				"description": "可选:要截的视口列表(最多 4 个)。不传则按 1440×900 截一张。",
				"items": {
					"type": "object",
					"properties": {
						"width": { "type": "number", "description": "CSS 像素宽(决定响应式断点),常用 375 / 768 / 1280 / 1440" },
						"height": { "type": "number", "description": "CSS 像素高,常用 812 / 800 / 900" },
						"dpr": { "type": "number", "description": "设备像素比,默认 1;想看清晰细节用 2(输出像素 = CSS × dpr)" },
						"mobile": { "type": "boolean", "description": "是否模拟移动端(同时切换触摸模拟;页面需声明 viewport meta 才按 device-width 布局)" }
					}
				}
			}
		},
		` + required + `
	}`
	if !needPrompt {
		return json.RawMessage(props)
	}
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": { "type": "string", "description": "页面地址,如 http://localhost:5173 或 https://example.com" },
			"viewports": {
				"type": "array",
				"description": "可选:要截的视口列表(最多 4 个)。不传则按 1440×900 截一张。",
				"items": {
					"type": "object",
					"properties": {
						"width": { "type": "number", "description": "CSS 像素宽(决定响应式断点)" },
						"height": { "type": "number", "description": "CSS 像素高" },
						"dpr": { "type": "number", "description": "设备像素比,默认 1" },
						"mobile": { "type": "boolean", "description": "是否模拟移动端" }
					}
				}
			},
			"prompt": { "type": "string", "description": "你想确认的视觉问题(必填,如「检查导航栏是否换行、有无横向溢出」)" }
		},
		"required": ["url", "prompt"]
	}`)
}

// runScreenshot 工具入口。
func runScreenshot(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		URL       string            `json:"url"`
		Viewports []shotViewportArg `json:"viewports"`
		Prompt    string            `json:"prompt"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	target, err := screenshotTargetURL(p.URL)
	if err != nil {
		return "", err
	}
	vps := make([]webdoc.Viewport, 0, len(p.Viewports))
	for _, vp := range p.Viewports {
		vps = append(vps, webdoc.ClampViewport(webdoc.Viewport{
			Width: vp.Width, Height: vp.Height, DPR: vp.DPR, Mobile: vp.Mobile,
		}))
	}
	truncated := 0
	if len(vps) > screenshotMaxViewports {
		truncated = len(vps) - screenshotMaxViewports
		vps = vps[:screenshotMaxViewports]
	}

	res, err := webdoc.Screenshot(ctx, webdoc.ShotOptions{URL: target, Viewports: vps})
	if err != nil {
		return "", err
	}

	saved, err := saveShots(ctx, res)
	if err != nil {
		return "", err
	}
	review := reviewShots(ctx, saved, p.Prompt)
	return formatScreenshotResult(res, saved, review, truncated), nil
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
