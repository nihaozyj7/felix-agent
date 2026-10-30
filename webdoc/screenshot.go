package webdoc

/* 本文件 = 页面截图(给 AI 做视觉自检用)。
 *
 * 与「抓正文」共用同一套无头浏览器基础设施(withPage / waitPageReady),差别有三:
 *   - 视口必须精确:用 Emulation.setDeviceMetricsOverride 指定 CSS 宽高与 dpr,
 *     而不是 --window-size(headless 下它含浏览器外框,并不等于 CSS 视口),
 *     这样才能可靠地触发响应式断点;
 *   - 截图前要多等一步:字体就绪 + 滚动触发懒加载 + 图片解码完成,否则截到的是
 *     骨架屏或破图,模型会把「还没画出来」误判成「样式没生效」,然后去改本来正确的代码;
 *   - 一个浏览器实例内切换视口连续拍多张:冷启动一次 300~800ms,三个宽度就三次
 *     冷启动很疼,而同一页面换视口只需重排,不必重新导航。
 *
 * 本文件只产出图片字节,不碰磁盘:落盘位置(对话附件目录)属于宿主的事,
 * 子包拿不到对话 id,写 temp 又会被保留期清扫(见根包 attachments.go)。
 */

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	// 注册解码器:截图后按实际字节判定输出尺寸
	_ "image/jpeg"
	_ "image/png"
)

// 视口与输出尺寸的边界(模型一定会填 100 或 99999,夹紧比报错省一轮往返)。
const (
	minViewportWidth  = 320
	maxViewportWidth  = 3840
	minViewportHeight = 240
	maxViewportHeight = 4320
	maxViewportDPR    = 3
	// maxShotHeight 全页截图的 CSS 高度上限(再高就只是把同一屏拉伸,没人看)。
	maxShotHeight = 20000
	// maxShotPixels 单张输出像素上限(宽×高×dpr²),超过直接报错要求缩小。
	maxShotPixels = 96 << 20
	// shotJPEGThreshold 输出像素超过该值时改用 JPEG:全页长图用 PNG 动辄十几 MB,
	// 而落盘图还要经视觉通道缩到长边 1568(见根包 vision_budget.go),PNG 无益。
	shotJPEGThreshold = 4 << 20
	// shotJPEGQuality 改 JPEG 时的质量。
	shotJPEGQuality = 85
	// shotMaxHeightDefault 全页截图的默认高度上限。
	shotMaxHeightDefault = 8000
	// shotTimeout 一次截图的总超时(含浏览器启停;抓正文的 DefaultTimeout 偏短)。
	shotTimeout = 60 * time.Second
	// reflowWait 同一页面切换视口后的重排/过渡等待。
	reflowWait = 300 * time.Millisecond
)

// Viewport 截图视口。Width/Height 是 **CSS 像素**(决定响应式断点),DPR 只影响
// 输出分辨率——两者不能合并:想看清细节就调 DPR,调 Width 会把断点搬走。
type Viewport struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	DPR    float64 `json:"dpr,omitempty"`
	Mobile bool    `json:"mobile,omitempty"`
}

// DefaultViewport 默认视口(常见桌面分辨率,像素比 1)。
var DefaultViewport = Viewport{Width: 1440, Height: 900, DPR: 1}

// ClampViewport 把视口夹到可用范围:缺省值补齐、越界收边、DPR 上限 3。
func ClampViewport(vp Viewport) Viewport {
	if vp.Width <= 0 {
		vp.Width = DefaultViewport.Width
	}
	if vp.Height <= 0 {
		vp.Height = DefaultViewport.Height
	}
	vp.Width = clampInt(vp.Width, minViewportWidth, maxViewportWidth)
	vp.Height = clampInt(vp.Height, minViewportHeight, maxViewportHeight)
	if vp.DPR <= 0 {
		vp.DPR = 1
	}
	if vp.DPR > maxViewportDPR {
		vp.DPR = maxViewportDPR
	}
	return vp
}

// Shot 一张截图。
type Shot struct {
	Viewport  Viewport `json:"viewport"`
	Data      []byte   `json:"-"` // 图片字节(PNG 或 JPEG,见 Mime)
	Mime      string   `json:"mime"`
	PixelW    int      `json:"pixelW"`    // 输出像素宽(= CSS 宽 × dpr)
	PixelH    int      `json:"pixelH"`    // 输出像素高
	CSSWidth  int      `json:"cssWidth"`  // 实际使用的 CSS 视口宽
	CSSHeight int      `json:"cssHeight"` // 实际截取的 CSS 高(全页时是文档高)
	Truncated bool     `json:"truncated"` // 全页高度被 MaxHeight 夹紧
	Overflow  bool     `json:"overflow"`  // 文档比视口宽(横向溢出/出现横向滚动条)
}

// ShotOptions 一次截图请求。
type ShotOptions struct {
	// URL 目标地址,支持 http/https/file。
	URL string
	// Viewports 要拍的视口列表(按顺序拍,最多调用方自行限制)。
	Viewports []Viewport
	// FullPage 截整页(含视口外的内容)。
	FullPage bool
	// MaxHeight 全页截图的高度上限(CSS px;<=0 用 shotMaxHeightDefault)。
	MaxHeight int
	// Timeout 总超时(<=0 用 shotTimeout)。
	Timeout time.Duration
}

// ShotResult 一次截图的结果。
type ShotResult struct {
	URL   string `json:"url"`   // 重定向之后的最终地址
	Title string `json:"title"` // 页面标题
	Shots []Shot `json:"shots"`
	Note  string `json:"note,omitempty"` // 附加说明(就绪等待超时等)
}

// Screenshot 打开页面并按多个视口截图。浏览器全局单实例(见 browser_slot.go)。
func Screenshot(ctx context.Context, opts ShotOptions) (*ShotResult, error) {
	target := strings.TrimSpace(opts.URL)
	if target == "" {
		return nil, errors.New("缺少 url")
	}
	vps := make([]Viewport, 0, len(opts.Viewports))
	for _, vp := range opts.Viewports {
		vps = append(vps, ClampViewport(vp))
	}
	if len(vps) == 0 {
		vps = []Viewport{DefaultViewport}
	}
	maxHeight := opts.MaxHeight
	if maxHeight <= 0 {
		maxHeight = shotMaxHeightDefault
	}
	maxHeight = clampInt(maxHeight, minViewportHeight, maxShotHeight)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = shotTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	bin, err := browserBinary()
	if err != nil {
		return nil, err
	}
	if err := acquireBrowserSlot(ctx); err != nil {
		return nil, fmt.Errorf("等待无头浏览器空闲失败: %w", err)
	}
	defer releaseBrowserSlot()

	res := &ShotResult{URL: target}
	err = withPage(ctx, bin, func(conn *cdpConn) error {
		for i, vp := range vps {
			if err := setViewport(ctx, conn, vp); err != nil {
				return fmt.Errorf("设置视口 %d×%d 失败: %w", vp.Width, vp.Height, err)
			}
			if i == 0 {
				if _, err := conn.call(ctx, "Page.navigate", map[string]any{"url": target}); err != nil {
					return fmt.Errorf("打开页面失败: %w", err)
				}
				if err := waitPageReady(ctx, conn); err != nil {
					return err
				}
			} else if err := sleepCtx(ctx, reflowWait); err != nil {
				return err
			}
			// 字体/懒加载/图片就绪:失败不致命(有些站点 fonts.ready 永不落地),
			// 但要如实告诉模型「可能没画完」,避免它把未渲染当成样式错误。
			if err := waitPaintReady(ctx, conn); err != nil && res.Note == "" {
				res.Note = "字体或图片未在限定时间内就绪,截图中可能有尚未加载完成的元素"
			}
			meta, err := pageMetrics(ctx, conn)
			if err != nil {
				return err
			}
			if i == 0 {
				if meta.URL != "" {
					res.URL = meta.URL
				}
				res.Title = meta.Title
				if meta.ContentType != "" && !isHTMLContentType(meta.ContentType) {
					return fmt.Errorf("%s 不是 HTML(Content-Type: %s),无法截图;"+
						"图片请用 view_image、PDF/下载类地址请改用 web_fetch", res.URL, meta.ContentType)
				}
			}
			shot, err := captureShot(ctx, conn, vp, meta, opts.FullPage, maxHeight)
			if err != nil {
				return err
			}
			res.Shots = append(res.Shots, *shot)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(res.Shots) == 0 {
		return nil, errors.New("没有生成任何截图")
	}
	return res, nil
}

// setViewport 用 CDP 覆盖视口(headless 下唯一可靠的「CSS 视口 + dpr」设定方式)。
func setViewport(ctx context.Context, c *cdpConn, vp Viewport) error {
	dpr := vp.DPR
	if dpr <= 0 {
		dpr = 1
	}
	if _, err := c.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             vp.Width,
		"height":            vp.Height,
		"deviceScaleFactor": dpr,
		"mobile":            vp.Mobile,
	}); err != nil {
		return err
	}
	// mobile 只改布局还不够:不启用触摸,部分站点仍按桌面渲染(如只给触屏出抽屉菜单)
	_, err := c.call(ctx, "Emulation.setTouchEmulationEnabled", map[string]any{
		"enabled":        vp.Mobile,
		"maxTouchPoints": 1,
	})
	return err
}

// waitPaintReady 等字体、懒加载图片就绪。失败只返回错误、不中断截图。
func waitPaintReady(ctx context.Context, c *cdpConn) error {
	const expr = `(async () => {
		try {
			if (document.fonts && document.fonts.ready) {
				await Promise.race([document.fonts.ready, new Promise(r => setTimeout(r, 3000))]);
			}
		} catch (e) {}
		// 滚一遍让 loading="lazy" 的图片进入视口(全页截图前必须做,否则下半页是空的)
		try {
			const h = Math.max(document.documentElement.scrollHeight || 0, document.body ? document.body.scrollHeight : 0);
			for (let y = 0; y < h; y += 600) { window.scrollTo(0, y); }
			window.scrollTo(0, 0);
		} catch (e) {}
		try {
			const imgs = Array.from(document.images || []);
			await Promise.all(imgs.map(i => (i.complete && i.naturalWidth > 0) ? null :
				new Promise(r => {
					i.addEventListener('load', r, { once: true });
					i.addEventListener('error', r, { once: true });
					setTimeout(r, 3000);
				})));
		} catch (e) {}
		return "ok";
	})()`
	waitCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if _, err := evalString(waitCtx, c, expr); err != nil {
		return err
	}
	return nil
}

// pageMetricsResult 页面尺寸与身份信息。
type pageMetricsResult struct {
	ScrollW     int
	ScrollH     int
	ClientW     int
	ClientH     int
	Title       string
	URL         string
	ContentType string
}

// pageMetrics 读取文档尺寸(全页截图前必须量,不能盲信视口高)。
func pageMetrics(ctx context.Context, c *cdpConn) (pageMetricsResult, error) {
	const expr = `(() => {
		const d = document.documentElement || {};
		const b = document.body || {};
		return JSON.stringify({
			scrollW: Math.max(d.scrollWidth || 0, b.scrollWidth || 0),
			scrollH: Math.max(d.scrollHeight || 0, b.scrollHeight || 0),
			clientW: d.clientWidth || 0,
			clientH: d.clientHeight || 0,
			title: document.title || "",
			url: location.href,
			contentType: document.contentType || ""
		});
	})()`
	raw, err := evalString(ctx, c, expr)
	if err != nil {
		return pageMetricsResult{}, err
	}
	var node struct {
		ScrollW     int    `json:"scrollW"`
		ScrollH     int    `json:"scrollH"`
		ClientW     int    `json:"clientW"`
		ClientH     int    `json:"clientH"`
		Title       string `json:"title"`
		URL         string `json:"url"`
		ContentType string `json:"contentType"`
	}
	if err := json.Unmarshal([]byte(raw), &node); err != nil {
		return pageMetricsResult{}, fmt.Errorf("解析页面尺寸失败: %w", err)
	}
	return pageMetricsResult{
		ScrollW: node.ScrollW, ScrollH: node.ScrollH,
		ClientW: node.ClientW, ClientH: node.ClientH,
		Title: node.Title, URL: node.URL, ContentType: node.ContentType,
	}, nil
}

// captureShot 按视口拍一张(FullPage 时用 clip 覆盖整页高度)。
func captureShot(ctx context.Context, c *cdpConn, vp Viewport, meta pageMetricsResult, fullPage bool, maxHeight int) (*Shot, error) {
	dpr := vp.DPR
	if dpr <= 0 {
		dpr = 1
	}
	cssW, cssH := vp.Width, vp.Height
	truncated := false
	if fullPage {
		cssH = meta.ScrollH
		if cssH < vp.Height {
			cssH = vp.Height // 内容比视口还短:按视口高截,保留留白
		}
		if cssH > maxHeight {
			cssH = maxHeight
			truncated = true
		}
	}
	if pixels := float64(cssW) * dpr * float64(cssH) * dpr; pixels > maxShotPixels {
		return nil, fmt.Errorf("截图尺寸过大(%d×%d CSS 像素 × %g 倍):请减小 width/height/dpr 或降低 maxHeight", cssW, cssH, dpr)
	}

	// captureBeyondViewport 只在全页(带 clip)时开:不开 clip 却开它,Chrome 会把
	// 整个文档都拍进来,「视口截图」就变成了整页截图(实测 812 高的视口出了 1320 高的图)。
	params := map[string]any{
		"format":                "png",
		"fromSurface":           true,
		"captureBeyondViewport": fullPage,
	}
	if fullPage {
		// clip 坐标系是 CSS 像素,scale 与设备像素比相乘 → 输出仍是 dpr 倍
		params["clip"] = map[string]any{"x": 0, "y": 0, "width": cssW, "height": cssH, "scale": 1}
	}
	mime := "image/png"
	if float64(cssW)*dpr*float64(cssH)*dpr > shotJPEGThreshold {
		params["format"] = "jpeg"
		params["quality"] = shotJPEGQuality
		mime = "image/jpeg"
	}

	raw, err := c.call(ctx, "Page.captureScreenshot", params)
	if err != nil {
		return nil, fmt.Errorf("截图失败: %w", err)
	}
	var out struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析截图结果失败: %w", err)
	}
	if out.Data == "" {
		return nil, errors.New("浏览器返回了空截图")
	}
	data, err := base64.StdEncoding.DecodeString(out.Data)
	if err != nil {
		return nil, fmt.Errorf("解码截图数据失败: %w", err)
	}
	pw, ph := cssW, cssH
	if cfg, _, derr := image.DecodeConfig(bytes.NewReader(data)); derr == nil {
		pw, ph = cfg.Width, cfg.Height // 以实际字节为准(clip 与 dpr 的换算容易记错)
	}
	return &Shot{
		Viewport:  vp,
		Data:      data,
		Mime:      mime,
		PixelW:    pw,
		PixelH:    ph,
		CSSWidth:  cssW,
		CSSHeight: cssH,
		Truncated: truncated,
		// 容差 1px:小数像素与圆角常让 scrollWidth 比 clientWidth 大 1,
		// 真溢出才算(否则每张图都报「横向溢出」,模型会去修根本不存在的 bug)
		Overflow: meta.ScrollW > meta.ClientW+1,
	}, nil
}

// isHTMLContentType 判断是否可按网页渲染(PDF/图片等交给别的工具)。
func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if ct == "" {
		return true
	}
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch ct {
	case "text/html", "application/xhtml+xml", "application/xml", "text/xml":
		return true
	}
	// 本地文件(file://)常给空或 text/plain,上面 ct=="" 已放行
	return false
}

// sleepCtx 可被取消的等待。
func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// clampInt 把整数夹到 [lo, hi]。
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
