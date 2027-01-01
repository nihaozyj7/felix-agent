package drawmcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

/* ================= AI 绘图 =================
 *
 * 接口与 WireGPT Studio 工作台一致(OpenAI 兼容 images 接口):
 *   POST <base>/v1/images/generations  文生图(JSON)
 *   POST <base>/v1/images/edits        参考图 / 蒙版编辑(multipart,字段 image 可多张 + mask)
 * 请求头 Authorization: Bearer <API Key>,响应 data[].b64_json 或 data[].url(需再下载)。
 *
 * 密钥与地址在设置里单独填写(DrawAPIKey / DrawBaseURL,不填密钥时宿主根本不会接入本 server)。
 * 生成的图片保存到 Config.DrawOutDir 返回的目录(当前对话工作区的 drawings/),
 * 工具结果里给出绝对路径 —— 模型把它写进回复,MdBlocks 就会用宿主登记的本地图片 URL 显示。
 */

const (
	// DrawName MCP 服务器 → AI 绘图 MCP server 名(工具全名 mcp__draw__draw)
	DrawName = "draw"

	drawDefaultBase  = "https://console-wiregpt.originraft.com" // 默认服务地址(WireGPT 工作台同款网关)
	drawGeneratePath = "/v1/images/generations"
	drawEditPath     = "/v1/images/edits"

	drawDefaultModel      = "gpt-image-2.6-sunburst"
	drawDefaultRatio      = "1:1"
	drawDefaultResolution = "1K"
	drawDefaultQuality    = "high"
	drawDefaultFormat     = "png"
	drawDefaultSVGModel   = "gpt-6.3-astra"

	drawMaxImages     = 16              // images 上限(与 WireGPT 面板一致:底图 + 参考图共 16)
	drawMaxN          = 4               // 单次生成张数上限
	drawMaxSide       = 3840            // 单边像素上限(与 WireGPT 一致)
	drawMaxInputBytes = 32 << 20        // 单张输入图体积上限
	drawBodyLimit     = 256 << 20       // 响应体读取上限(base64 大图可能几十 MB)
	drawTimeout       = 5 * time.Minute // 单次生成 / 编辑请求超时(与宿主 MCP 调用超时对齐)
	drawDownloadLimit = 2 * time.Minute // CDN 下载超时
)

// drawRatios 可用画幅(与 WireGPT 的比例面板一致):k = 宽:高
var drawRatios = map[string][2]int{
	"1:1":  {1, 1},
	"4:3":  {4, 3},
	"3:4":  {3, 4},
	"3:2":  {3, 2},
	"2:3":  {2, 3},
	"16:9": {16, 9},
	"9:16": {9, 16},
	"21:9": {21, 9},
}

// drawTiers 清晰度档 → 长边目标像素(短边按比例算,取 16 倍数、不超过 3840)
var drawTiers = map[string]int{"1K": 1024, "2K": 2048, "4K": 3840}

var (
	drawQualityValues    = []string{"auto", "low", "medium", "high", "xhigh", "max"}
	drawComplexityValues = []string{"auto", "low", "medium", "high"}
	drawBackgroundValues = []string{"auto", "opaque", "transparent"}
	drawFormatValues     = []string{"png", "jpeg", "webp", "gif", "svg"}
	drawRatioValues      = []string{"1:1", "4:3", "3:4", "3:2", "2:3", "16:9", "9:16", "21:9", "auto"}
	drawResolutionValues = []string{"1K", "2K", "4K"}
	drawSizeRe           = regexp.MustCompile(`^(\d{2,4})x(\d{2,4})$`)
)

// drawToolDesc 工具描述:写清两种用法(文生图 / 参考图编辑)与结果怎么展示
const drawToolDesc = `用 AI 绘图模型生成图片(文生图),或按参考图改图(图生图 / 蒙版编辑)。

- 文生图:只传 prompt。用 ratio + resolution 选画幅与清晰度(默认 1:1、1K),或用 size 直接给 "宽x高"。
- 改图 / 图生图:再传 images(本地参考图路径,第 1 张是底图,最多 16 张),prompt 写要改什么;可选 mask 蒙版(透明区域为要重绘的部分)。

结果保存在当前对话工作区的 drawings/ 目录,返回每张图片的绝对路径:把路径原样写进回复即可在气泡里显示图片,需要自己检查画面时用 view_image 打开它。

按绘图服务的实际用量计费(张数越多、resolution / quality 越高越贵),拿不准时先用默认参数;同一需求不要重复生成。`

// drawRequest 解析后的绘图参数
type drawRequest struct {
	Prompt     string
	Model      string
	Ratio      string
	Resolution string
	Size       string
	Quality    string
	Complexity string
	N          int
	Background string
	Format     string
	Compress   int
	FrameCount int
	FrameDurMs int
	SVGModel   string
	Images     []string
	Mask       string
}

// NewServer 构造 AI 绘图 MCP server(单工具 draw,文生图与编辑共用一个入口)
func NewServer(cfg ConfigFunc) *server.MCPServer {
	s := server.NewMCPServer(DrawName, "0.1.0", server.WithToolCapabilities(true))

	tool := mcp.NewTool("draw",
		mcp.WithTitleAnnotation("AI 绘图"),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithDescription(drawToolDesc),
		mcp.WithString("prompt",
			mcp.Required(),
			mcp.Description("画面描述。文生图时写完整画面;编辑时只写要改动的部分与必须保留的内容"),
		),
		mcp.WithString("model",
			mcp.Description("绘图模型,默认 "+drawDefaultModel+";可选 gpt-image-2.6-sunburst(细节更好)或 gpt-image-2.6-flare(更快)"),
		),
		mcp.WithString("ratio",
			mcp.Enum(drawRatioValues...),
			mcp.Description("画幅比例,默认 1:1;auto = 交给模型。传了 size 时忽略"),
		),
		mcp.WithString("resolution",
			mcp.Enum(drawResolutionValues...),
			mcp.Description("清晰度(长边像素):1K=1024 / 2K=2048 / 4K=3840,默认 1K。传了 size 时忽略"),
		),
		mcp.WithString("size",
			mcp.Description(`自定义尺寸 "宽x高"(如 1024x1536),留空按 ratio + resolution 计算`),
		),
		mcp.WithString("quality",
			mcp.Enum(drawQualityValues...),
			mcp.Description("质量档,默认 high"),
		),
		mcp.WithString("complexity",
			mcp.Enum(drawComplexityValues...),
			mcp.Description("画面复杂度(仅 2.6 模型生效):auto / low / medium / high"),
		),
		mcp.WithInteger("n",
			mcp.Min(1), mcp.Max(drawMaxN),
			mcp.Description("生成张数 1~4,默认 1"),
		),
		mcp.WithString("background",
			mcp.Enum(drawBackgroundValues...),
			mcp.Description("背景:auto / opaque / transparent(透明背景需 png 或 webp)"),
		),
		mcp.WithString("format",
			mcp.Enum(drawFormatValues...),
			mcp.Description("输出格式:png(默认)/ jpeg / webp / gif(动图)/ svg(矢量图,只能文生图且 n=1)"),
		),
		mcp.WithInteger("compression",
			mcp.Min(0), mcp.Max(100),
			mcp.Description("jpeg / webp 的输出压缩质量 0~100,默认 85"),
		),
		mcp.WithInteger("frame_count",
			mcp.Min(2), mcp.Max(16),
			mcp.Description("gif 帧数 2~16,默认 9"),
		),
		mcp.WithInteger("frame_duration_ms",
			mcp.Min(20), mcp.Max(2000),
			mcp.Description("gif 每帧时长(毫秒,按 10 取整)20~2000,默认 200"),
		),
		mcp.WithString("svg_model",
			mcp.Description("format=svg 时负责写 SVG 代码的文本模型,默认 "+drawDefaultSVGModel),
		),
		mcp.WithArray("images",
			mcp.WithStringItems(),
			mcp.Description("参考图的本地路径(第 1 张是底图,最多 16 张)。传了就进入编辑模式"),
		),
		mcp.WithString("mask",
			mcp.Description("蒙版 PNG 的本地路径(透明区域为需要重绘的部分,仅编辑时可用;不传 = 整图参考)"),
		),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return runDraw(ctx, cfg, req)
	})
	return s
}

// runDraw 执行一次文生图 / 编辑,把结果图片落盘并返回路径清单
func runDraw(ctx context.Context, cfg ConfigFunc, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var c Config
	if cfg != nil {
		c = cfg()
	}
	apiKey := strings.TrimSpace(c.DrawAPIKey)
	if apiKey == "" {
		return mcp.NewToolResultError("未配置绘图密钥:请在 设置 → MCP 与技能 → MCP 服务器 → AI 绘图 中填写绘图密钥"), nil
	}
	base := strings.TrimRight(strings.TrimSpace(c.DrawBaseURL), "/")
	if base == "" {
		base = drawDefaultBase
	}
	base = strings.TrimSuffix(base, "/v1") // 允许用户把 /v1 一起粘进来

	dr, err := parseDrawRequest(req.GetArguments())
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	payload, err := dr.payload()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	outDir := ""
	if c.DrawOutDir != nil {
		outDir = strings.TrimSpace(c.DrawOutDir(ctx))
	}
	if outDir == "" {
		return mcp.NewToolResultError("找不到当前对话的工作区,无法保存图片"), nil
	}

	start := time.Now()
	var status int
	var raw []byte
	if len(dr.Images) > 0 {
		status, raw, err = postDrawEdits(ctx, base+drawEditPath, apiKey, payload, dr)
	} else {
		status, raw, err = postDrawGenerations(ctx, base+drawGeneratePath, apiKey, payload)
	}
	if err != nil {
		return mcp.NewToolResultError("绘图请求失败: " + err.Error()), nil
	}
	if status != http.StatusOK {
		return mcp.NewToolResultError(drawErrorMessage(status, raw, base)), nil
	}

	imgs, uerr := parseDrawResponse(raw)
	if uerr != nil {
		return mcp.NewToolResultError(uerr.Error()), nil
	}

	type saved struct {
		path   string
		w, h   int
		format string
	}
	var ok []saved
	var fails []string
	// 同一秒内多次调用或 n>1 时用序号区分文件名
	stamp := time.Now().Format("20060102-150405")
	for i, im := range imgs {
		data := im.blob
		if data == nil {
			data, err = downloadDrawImage(ctx, im.url, base, apiKey)
			if err != nil {
				fails = append(fails, fmt.Sprintf("第 %d 张下载失败: %v(地址: %s)", i+1, err, im.url))
				continue
			}
		}
		path, werr := saveDrawImage(outDir, stamp, i+1, data, dr.Format)
		if werr != nil {
			fails = append(fails, fmt.Sprintf("第 %d 张保存失败: %v", i+1, werr))
			continue
		}
		w, h := drawImageDims(data)
		ok = append(ok, saved{path: path, w: w, h: h, format: strings.TrimPrefix(drawExt(data, dr.Format), ".")})
	}

	elapsed := time.Since(start).Seconds()
	if len(ok) == 0 {
		msg := fmt.Sprintf("绘图失败:接口返回了 %d 张图片,但一张也没能保存下来", len(imgs))
		if len(fails) > 0 {
			msg += "\n- " + strings.Join(fails, "\n- ")
		}
		return mcp.NewToolResultError(msg), nil
	}

	sizeNote := dr.Size
	if sizeNote == "" {
		sizeNote = "auto"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "已生成 %d 张图片(%s · %s · quality=%s · %s · 耗时 %.1f 秒),保存在工作区:\n\n",
		len(ok), dr.Model, sizeNote, dr.Quality, strings.ToUpper(ok[0].format), elapsed)
	for i, s := range ok {
		if s.w > 0 && s.h > 0 {
			fmt.Fprintf(&sb, "%d. %s (%dx%d)\n", i+1, s.path, s.w, s.h)
		} else {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, s.path)
		}
	}
	if len(fails) > 0 {
		sb.WriteString("\n以下图片没能取回(已计费):\n- " + strings.Join(fails, "\n- ") + "\n")
	}
	sb.WriteString("\n把上面的绝对路径原样写进回复,气泡里就会显示图片;需要自己看画面请用 view_image 打开。")
	return mcp.NewToolResultText(sb.String()), nil
}

// parseDrawRequest 把工具参数解析成 drawRequest(含取值范围校验与默认值)
func parseDrawRequest(args map[string]any) (drawRequest, error) {
	r := drawRequest{
		Prompt:     strings.TrimSpace(argString(args, "prompt")),
		Model:      strings.TrimSpace(argString(args, "model")),
		Ratio:      strings.ToLower(strings.TrimSpace(argString(args, "ratio"))),
		Resolution: strings.ToUpper(strings.TrimSpace(argString(args, "resolution"))),
		Size:       strings.ToLower(strings.TrimSpace(argString(args, "size"))),
		Quality:    strings.ToLower(strings.TrimSpace(argString(args, "quality"))),
		Complexity: strings.ToLower(strings.TrimSpace(argString(args, "complexity"))),
		N:          argInt(args, "n", 1),
		Background: strings.ToLower(strings.TrimSpace(argString(args, "background"))),
		Format:     strings.ToLower(strings.TrimSpace(argString(args, "format"))),
		Compress:   argInt(args, "compression", 0),
		FrameCount: argInt(args, "frame_count", 0),
		FrameDurMs: argInt(args, "frame_duration_ms", 0),
		SVGModel:   strings.TrimSpace(argString(args, "svg_model")),
		Images:     argStrings(args, "images"),
		Mask:       strings.TrimSpace(argString(args, "mask")),
	}
	if r.Prompt == "" {
		return r, errors.New("prompt 不能为空")
	}
	if r.Model == "" {
		r.Model = drawDefaultModel
	}
	if r.Quality == "" {
		r.Quality = drawDefaultQuality
	}
	if !containsString(drawQualityValues, r.Quality) {
		return r, fmt.Errorf("quality 只能是 %s", strings.Join(drawQualityValues, " / "))
	}
	if r.Complexity == "" {
		r.Complexity = "auto"
	}
	if !containsString(drawComplexityValues, r.Complexity) {
		return r, fmt.Errorf("complexity 只能是 %s", strings.Join(drawComplexityValues, " / "))
	}
	if r.Background == "" {
		r.Background = "auto"
	}
	if !containsString(drawBackgroundValues, r.Background) {
		return r, fmt.Errorf("background 只能是 %s", strings.Join(drawBackgroundValues, " / "))
	}
	if r.Format == "" {
		r.Format = drawDefaultFormat
	}
	if r.Format == "jpg" {
		r.Format = "jpeg"
	}
	if !containsString(drawFormatValues, r.Format) {
		return r, fmt.Errorf("format 只能是 %s", strings.Join(drawFormatValues, " / "))
	}
	if r.N < 1 {
		r.N = 1
	}
	if r.N > drawMaxN {
		return r, fmt.Errorf("n 最大 %d(一次最多生成 %d 张)", drawMaxN, drawMaxN)
	}
	if r.Ratio == "" {
		r.Ratio = drawDefaultRatio
	}
	if r.Ratio != "auto" {
		if _, ok := drawRatios[r.Ratio]; !ok {
			return r, fmt.Errorf("ratio 只能是 %s", strings.Join(drawRatioValues, " / "))
		}
	}
	if r.Resolution == "" {
		r.Resolution = drawDefaultResolution
	}
	if _, ok := drawTiers[r.Resolution]; !ok {
		return r, fmt.Errorf("resolution 只能是 %s", strings.Join(drawResolutionValues, " / "))
	}
	if r.Size != "" && r.Size != "auto" {
		if err := validateDrawSize(r.Size); err != nil {
			return r, err
		}
	}
	if len(r.Images) > drawMaxImages {
		return r, fmt.Errorf("images 最多 %d 张", drawMaxImages)
	}
	if r.Mask != "" && len(r.Images) == 0 {
		return r, errors.New("mask 只能配合 images(参考图)使用")
	}
	if len(r.Images) > 0 {
		if r.Format == "svg" {
			return r, errors.New("SVG 输出只支持文生图(不要传 images)")
		}
		if r.Format == "gif" {
			r.Mask = "" // gif 不支持蒙版(与 WireGPT 一致:丢掉蒙版仍可带参考图)
		}
	}
	// n 与 format 的联动在 payload() 里统一处理(svg 强制 n=1)
	return r, nil
}

// payload 按参数拼请求字段(auto / 空一律省略),并回填最终 size
func (r *drawRequest) payload() (map[string]any, error) {
	p := map[string]any{
		"model":           r.Model,
		"prompt":          r.Prompt,
		"response_format": "b64_json", // 让网关尽量直接回 base64,省掉一趟 CDN 下载
		"n":               r.N,
	}
	if size := r.finalSize(); size != "" {
		r.Size = size // 回填最终尺寸,工具结果里展示的就是实际下发的 size
		p["size"] = size
	}
	if r.Quality != "auto" {
		p["quality"] = r.Quality
	}
	if r.Complexity != "auto" && strings.Contains(r.Model, "2.6") {
		p["complexity"] = r.Complexity
	}
	if r.Background != "auto" {
		p["background"] = r.Background
	}
	if r.Format != "auto" {
		p["output_format"] = r.Format
		switch r.Format {
		case "jpeg", "webp":
			c := r.Compress
			if c <= 0 || c > 100 {
				c = 85
			}
			p["output_compression"] = c
		case "gif":
			fc := r.FrameCount
			if fc < 2 || fc > 16 {
				fc = 9
			}
			dur := r.FrameDurMs
			if dur < 20 || dur > 2000 {
				dur = 200
			}
			dur = dur / 10 * 10
			p["frame_count"] = fc
			p["frame_duration_ms"] = dur
			delete(p, "background")
		case "svg":
			sm := r.SVGModel
			if sm == "" {
				sm = drawDefaultSVGModel
			}
			p["svg"] = map[string]any{"model": sm}
			p["n"] = 1 // svg 只能 n=1
			r.N = 1
			delete(p, "background")
		}
	}
	if len(r.Images) > 0 {
		delete(p, "background") // edits 接口对 background 支持不稳定,不传(与 WireGPT 一致)
	}
	return p, nil
}

// finalSize 计算最终尺寸:size 显式给了就用它;ratio=auto 不给;否则按比例 + 清晰度算
func (r *drawRequest) finalSize() string {
	if r.Size != "" && r.Size != "auto" {
		return r.Size
	}
	if r.Ratio == "auto" {
		return ""
	}
	return drawSizeFor(r.Ratio, r.Resolution)
}

// drawSizeFor 比例 + 清晰度 → 具体尺寸(长边向档位靠,短边按比例算,都取 16 倍数)
func drawSizeFor(ratio, resolution string) string {
	rb, ok := drawRatios[ratio]
	if !ok || rb[0] <= 0 || rb[1] <= 0 {
		return ""
	}
	tier := drawTiers[resolution]
	if tier == 0 {
		tier = drawTiers[drawDefaultResolution]
	}
	w, h := 0, 0
	if rb[0] >= rb[1] {
		w = tier
		h = tier * rb[1] / rb[0]
	} else {
		h = tier
		w = tier * rb[0] / rb[1]
	}
	return fmt.Sprintf("%dx%d", drawClampSide(w), drawClampSide(h))
}

// drawClampSide 取 16 的倍数并夹在 [64, 3840]
func drawClampSide(v int) int {
	n := (v + 8) / 16 * 16
	if n < 64 {
		n = 64
	}
	if n > drawMaxSide {
		n = drawMaxSide
	}
	return n
}

// validateDrawSize 校验 "宽x高" 格式的尺寸
func validateDrawSize(s string) error {
	m := drawSizeRe.FindStringSubmatch(s)
	if m == nil {
		return fmt.Errorf("size 格式应为 \"宽x高\"(如 1024x1536)或 auto,收到 %q", s)
	}
	w, _ := strconv.Atoi(m[1])
	h, _ := strconv.Atoi(m[2])
	if w < 64 || h < 64 || w > drawMaxSide || h > drawMaxSide {
		return fmt.Errorf("size 的宽高应在 64~%d 之间,收到 %q", drawMaxSide, s)
	}
	return nil
}

/* ---------------- HTTP ---------------- */

// drawImgResponse 绘图接口响应体
type drawImgResponse struct {
	Data []struct {
		B64JSON string `json:"b64_json"`
		URL     string `json:"url"`
	} `json:"data"`
	Usage json.RawMessage `json:"usage"`
}

// fetchedDrawImg 一张返回的图:要么已有原始字节(b64),要么只有待下载地址
type fetchedDrawImg struct {
	blob []byte
	url  string
}

// postDrawGenerations 文生图(JSON)
func postDrawGenerations(ctx context.Context, url, apiKey string, payload map[string]any) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, drawTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	return doDrawRequest(httpReq)
}

// postDrawEdits 参考图 / 蒙版编辑(multipart:字段在前,image 可多张,mask 单张)
func postDrawEdits(ctx context.Context, url, apiKey string, payload map[string]any, r drawRequest) (int, []byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range payload {
		if k == "svg" {
			continue // edits 不支持 svg(parseDrawRequest 已拦下)
		}
		if err := mw.WriteField(k, fmt.Sprint(v)); err != nil {
			return 0, nil, err
		}
	}
	for i, p := range r.Images {
		data, mime, err := readDrawInput(p)
		if err != nil {
			return 0, nil, fmt.Errorf("参考图 %d 读取失败: %w", i+1, err)
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image"; filename="image_%d%s"`, i, drawExt(data, mime)))
		h.Set("Content-Type", mime)
		part, err := mw.CreatePart(h)
		if err != nil {
			return 0, nil, err
		}
		if _, err := part.Write(data); err != nil {
			return 0, nil, err
		}
	}
	if r.Mask != "" {
		data, _, err := readDrawInput(r.Mask)
		if err != nil {
			return 0, nil, fmt.Errorf("蒙版读取失败: %w", err)
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", `form-data; name="mask"; filename="mask.png"`)
		h.Set("Content-Type", "image/png")
		part, err := mw.CreatePart(h)
		if err != nil {
			return 0, nil, err
		}
		if _, err := part.Write(data); err != nil {
			return 0, nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return 0, nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, drawTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, &buf)
	if err != nil {
		return 0, nil, err
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	return doDrawRequest(httpReq)
}

// doDrawRequest 发请求并读响应体(失败时尽力带回响应体,供错误信息使用)
func doDrawRequest(req *http.Request) (int, []byte, error) {
	client := &http.Client{Timeout: drawTimeout}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, rerr := io.ReadAll(io.LimitReader(res.Body, drawBodyLimit))
	if rerr != nil {
		return res.StatusCode, nil, rerr
	}
	return res.StatusCode, raw, nil
}

// parseDrawResponse 解析响应:b64 就地解码,URL 留给后面下载
func parseDrawResponse(raw []byte) ([]fetchedDrawImg, error) {
	var parsed drawImgResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("绘图响应解析失败: %s", drawErrDetail(raw))
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("接口没有返回图片: %s", drawErrDetail(raw))
	}
	out := make([]fetchedDrawImg, 0, len(parsed.Data))
	for _, d := range parsed.Data {
		switch {
		case d.B64JSON != "":
			b, err := base64.StdEncoding.DecodeString(d.B64JSON)
			if err != nil {
				return nil, fmt.Errorf("返回的 base64 解码失败: %v", err)
			}
			out = append(out, fetchedDrawImg{blob: b})
		case d.URL != "":
			out = append(out, fetchedDrawImg{url: d.URL})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("接口未返回可用图片")
	}
	return out, nil
}

// downloadDrawImage 下载响应里的图片地址(同源地址带 Bearer 鉴权,与 WireGPT 一致)
func downloadDrawImage(ctx context.Context, urlStr, base, apiKey string) ([]byte, error) {
	u := strings.TrimSpace(urlStr)
	if u == "" {
		return nil, errors.New("空的图片地址")
	}
	if !strings.HasPrefix(u, "http") {
		u = base + "/" + strings.TrimLeft(u, "/")
	}
	reqCtx, cancel := context.WithTimeout(ctx, drawDownloadLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if base != "" && strings.HasPrefix(u, base) {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := &http.Client{Timeout: drawDownloadLimit}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d(下载链接可能已过期)", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, drawBodyLimit))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("下载到的图片为空")
	}
	return data, nil
}

// drawErrorMessage 把 HTTP 错误码翻成可执行的中文提示
func drawErrorMessage(status int, raw []byte, base string) string {
	detail := drawErrDetail(raw)
	var hint string
	switch {
	case status == http.StatusUnauthorized:
		hint = "绘图密钥缺失或无效,请到 设置 → MCP 与技能 → MCP 服务器 → AI 绘图 检查密钥"
	case status == http.StatusPaymentRequired:
		hint = "绘图账户余额不足,请先充值"
	case status == http.StatusForbidden:
		hint = "请求被安全策略拒绝"
	case status == http.StatusNotFound:
		hint = fmt.Sprintf("绘图端点不存在,请检查设置里的服务地址(当前 %s)", base)
	case status == http.StatusRequestTimeout:
		hint = "请求超时,可稍后重试"
	case status == http.StatusRequestEntityTooLarge:
		hint = "请求体过大,请减少参考图数量或缩小尺寸"
	case status == http.StatusTooManyRequests:
		hint = "请求过于频繁,稍等片刻后重试"
	case status == http.StatusBadRequest:
		hint = "请求不合法(提示词被审核拦截、参数不被支持或参考图有问题)"
	case status >= 500:
		hint = "绘图服务端错误,可稍后重试"
	default:
		hint = "请求失败"
	}
	if detail != "" {
		return fmt.Sprintf("绘图失败(HTTP %d):%s(%s)", status, hint, truncateRunes(detail, 300))
	}
	return fmt.Sprintf("绘图失败(HTTP %d):%s", status, hint)
}

// drawErrDetail 从错误响应里提取可读的错误说明
func drawErrDetail(raw []byte) string {
	var e apiErrorBody
	if json.Unmarshal(raw, &e) == nil {
		if m := strings.TrimSpace(e.Error.Message); m != "" {
			return m
		}
	}
	var alt struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(raw, &alt) == nil {
		if m := strings.TrimSpace(alt.Message); m != "" {
			return m
		}
		if d := strings.TrimSpace(alt.Detail); d != "" {
			return d
		}
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}

/* ---------------- 落盘 ---------------- */

// readDrawInput 读取一张本地输入图(参考图 / 蒙版),校验存在且是图片
func readDrawInput(path string) (data []byte, mime string, err error) {
	p := strings.Trim(strings.TrimSpace(path), `"`)
	if p == "" {
		return nil, "", errors.New("路径为空")
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil, "", fmt.Errorf("找不到文件 %s", p)
	}
	if info.IsDir() {
		return nil, "", fmt.Errorf("%s 是目录,不是图片", p)
	}
	if info.Size() > drawMaxInputBytes {
		return nil, "", fmt.Errorf("%s 超过 %dMB", p, drawMaxInputBytes>>20)
	}
	data, err = os.ReadFile(p)
	if err != nil {
		return nil, "", err
	}
	mime = drawSniffMime(data)
	if mime == "" {
		return nil, "", fmt.Errorf("%s 不是可识别的图片", p)
	}
	return data, mime, nil
}

// drawSniffMime 按文件头判定图片 MIME(认不出返回空串)
func drawSniffMime(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	m := http.DetectContentType(data)
	if strings.HasPrefix(m, "image/") {
		if i := strings.IndexByte(m, ';'); i >= 0 {
			m = m[:i]
		}
		return m
	}
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	if bytes.Contains(bytes.ToLower(head), []byte("<svg")) {
		return "image/svg+xml"
	}
	return ""
}

// drawExt 按实际字节判定扩展名(含点),认不出时退回请求的 format
func drawExt(data []byte, wantFormat string) string {
	switch drawSniffMime(data) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	}
	switch strings.ToLower(strings.TrimPrefix(wantFormat, ".")) {
	case "jpeg", "jpg", "image/jpeg":
		return ".jpg"
	case "webp", "image/webp":
		return ".webp"
	case "gif", "image/gif":
		return ".gif"
	case "svg", "image/svg+xml":
		return ".svg"
	}
	return ".png"
}

// drawImageDims 从图片头解析像素尺寸(解不出返回 0,0)
func drawImageDims(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// saveDrawImage 把一张图片写进 outDir,返回绝对路径。
// 文件名 draw-<时间戳>-<序号><扩展名>,重名时追加 -2、-3…
func saveDrawImage(outDir, stamp string, idx int, data []byte, wantFormat string) (string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	ext := drawExt(data, wantFormat)
	base := fmt.Sprintf("draw-%s-%d", stamp, idx)
	path := filepath.Join(outDir, base+ext)
	for n := 2; ; n++ {
		_, statErr := os.Stat(path)
		if os.IsNotExist(statErr) {
			break
		}
		path = filepath.Join(outDir, fmt.Sprintf("%s-%d%s", base, n, ext))
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	abs, aerr := filepath.Abs(path)
	if aerr != nil {
		return path, nil
	}
	return abs, nil
}

/* ---------------- 小工具 ---------------- */

// argStrings 读取字符串数组参数(非数组或元素类型不符时忽略该元素)
func argStrings(args map[string]any, key string) []string {
	var out []string
	switch v := args[key].(type) {
	case []any:
		for _, it := range v {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string: // 只传了一张时容忍直接给字符串
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// containsString 是否在候选列表里
func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

type Config struct {
	// DrawBaseURL / DrawAPIKey 绘图服务(OpenAI 兼容 images 接口)。
	// 绘图密钥为空时宿主根本不会接入 DrawName 这个 server(设置界面填了密钥才启用)。
	DrawBaseURL string
	DrawAPIKey  string
	// DrawOutDir 返回本次绘图结果要保存的目录(宿主传当前对话工作区的 drawings/);
	// nil 或返回空串 = 拿不到工作区,工具报错
	DrawOutDir func(ctx context.Context) string
}
type ConfigFunc func() Config

// argString 读取字符串参数(非字符串类型按空处理)
func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

// argInt 读取整数参数(JSON 数字反序列化为 float64),缺失或类型不符时用默认值
func argInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return def
}

type apiErrorBody struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

// truncateRunes 按字符(而非字节)截断,避免切碎多字节字符
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
