package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/agent"
	"felix/video"
)

/* ================= view_video:让模型主动把视频带进上下文 =================
 *
 * 与 view_image 同构,只是媒体换成视频,并且多了「图片序列」这一路输入:
 *   - path 模式:给一个视频文件,工具内部按 fps 抽帧并压到 480P 重编码;
 *   - images 模式:给一组连续图片 + 帧间隔,工具内部合成视频。
 * 为什么要由工具合成而不是让模型自己拼 ffmpeg 命令:
 *   - 动画/游戏逐帧渲染图这类场景,模型很难自己选出合适的帧率与分辨率;
 *   - 统一走 480P + H.264,体积与 token 都可控。
 *
 * 双模(说明与参数按当前模型能力动态渲染,见 Tool.Dynamic):
 *   - 当前模型支持视频输入 → 视频以 video_url part 附加进本轮上下文,看完即降级为一行占位;
 *   - 当前模型不支持 → 传 prompt,转调设置里的「视频代看模型」,把它的文字结论回填给当前模型。
 *
 * 依赖:本机 ffmpeg(设置里可指定路径,否则 PATH 探测)。
 */

const (
	// viewVideoDescSelf 支持视频输入时的说明。
	viewVideoDescSelf = "查看指定视频内容。可以用 path 传入一个视频文件(工具内部按 fps 抽帧并压到 480P 重编码)," +
		"也可以用 images 传入一组按时间顺序排列的连续图片帧 + interval(相邻帧间隔秒数),由工具合成视频。" +
		"调用后视频会作为视觉输入直接附加到本轮上下文,返回一句确认;视频仅本轮可见、不持久保存,需要再看时重新调用本工具。"
	viewVideoDescHelperPrefix = "向支持多模态的大模型询问关于某段视频的信息。当前模型不支持视频输入," +
		"本工具会抽帧/合成出 480P 视频后交给视频代看模型("
	viewVideoDescHelperSuffix = ")代看,返回它的文字描述。" +
		"参数支持 path(视频文件)或 images + interval(连续图片帧与间隔);prompt:你想知道的关于视频的信息(必填)。"
	viewVideoDescNoHelper = "向支持多模态的大模型询问关于某段视频的信息,但当前模型不支持视频输入且尚未配置视频代看模型,调用会失败。" +
		"请提示用户在「设置 → 模型」里指定视频代看模型(并先勾选该模型支持视频输入);在此之前不要调用本工具。"
)

// viewVideoLimitNote 描述里的限额说明(与 agent.MaxAttachedVideos 同口径)。
func viewVideoLimitNote() string {
	return fmt.Sprintf("单轮最多携带 %d 个视频。", agent.MaxAttachedVideos)
}

// viewVideoSchema 返回 view_video 的参数 schema:需要 prompt 时(代看模型)列为必填。
func viewVideoSchema(needPrompt bool) json.RawMessage {
	props := `"path": { "type": "string", "description": "视频文件路径(相对工作区或绝对路径);与 images 二选一" },
				"images": { "type": "array", "items": { "type": "string" }, "description": "按时间顺序排列的连续图片帧路径(至少 2 张);与 path 二选一,工具会把它们按 interval 合成视频" },
				"interval": { "type": "number", "description": "images 模式下相邻两帧的时间间隔(秒),默认 1;例如逐帧渲染的动画可为 0.1" },
				"fps": { "type": "number", "description": "path 模式下每秒抽取的帧数(0.1~10),默认 2;越高时序越细,token 越多" }`
	if !needPrompt {
		return json.RawMessage(`{
			"type": "object",
			"properties": { ` + props + ` }
		}`)
	}
	return json.RawMessage(`{
		"type": "object",
		"properties": { ` + props + `,
				"prompt": { "type": "string", "description": "你想从视频中获取的信息(必填,如「描述这段动画的动作与镜头」)" }
			},
		"required": ["prompt"]
	}`)
}

func init() {
	registerTool(&Tool{
		Name: "view_video",
		Description: "查看视频内容。当前模型支持视频输入时,视频会作为视觉输入直接附加到本轮上下文;" +
			"不支持时把视频交给设置中的「视频代看模型」代看(此时必须传 prompt)。" +
			"支持传入视频文件(path),也支持传入一组连续图片帧 + 帧间隔(images/interval),由工具合成 480P 视频。",
		ReadOnly: true,
		Schema:   viewVideoSchema(false),
		// 按当前模型能力切换「说明 + 参数」:支持视频的模型只需 path/images;不支持的必须带 prompt。
		Dynamic: func(v agent.ToolView) (string, json.RawMessage) {
			if v.VideoCapable {
				return viewVideoDescSelf + viewVideoLimitNote(), viewVideoSchema(false)
			}
			if v.VideoHelper != "" {
				return viewVideoDescHelperPrefix + v.VideoHelper + viewVideoDescHelperSuffix, viewVideoSchema(true)
			}
			return viewVideoDescNoHelper, viewVideoSchema(true)
		},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path     string   `json:"path"`
				Images   []string `json:"images"`
				Interval float64  `json:"interval"`
				FPS      float64  `json:"fps"`
				Prompt   string   `json:"prompt"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" && len(p.Images) == 0 {
				return "", fmt.Errorf("必须提供 path(视频文件)或 images(连续图片帧)之一")
			}
			if strings.TrimSpace(p.Path) != "" && len(p.Images) > 0 {
				return "", fmt.Errorf("path 与 images 只能二选一")
			}

			ffmpegHint, defaultFps := "", defaultVideoFps
			if h := agent.HostFrom(ctx); h != nil {
				ffmpegHint, defaultFps = h.VideoPrefs()
			}
			tool, err := video.NewTool(ffmpegHint)
			if err != nil {
				// ffmpeg 缺失:错误信息已带处置建议(设置里指定路径 / 加入 PATH)
				return "", err
			}

			workDir, err := videoWorkDir(ctx)
			if err != nil {
				return "", err
			}
			defer os.RemoveAll(workDir) // 临时视频用完即删(体积大,不长期占用磁盘)

			var (
				out      = filepath.Join(workDir, "media.mp4")
				name     string
				fps      = p.FPS
				duration float64
				rawSec   float64 // 素材原始时长(秒):超上限时用于告知「只分析了前 N 秒」
			)
			if len(p.Images) > 0 {
				name, duration, rawSec, err = composeFromImages(ctx, tool, p.Images, p.Interval, workDir, out)
				if err != nil {
					return "", err
				}
				// 合成视频的帧率由 interval 反推;必须夹到 0.1~10,
				// 否则极小 interval(如 0.02s)会写出 fps=50 的越界 video_url part。
				fps = clampFps(1/normalizeInterval(p.Interval), defaultFps)
			} else {
				name, duration, rawSec, err = normalizeFromVideo(ctx, tool, p.Path, p.FPS, defaultFps, out)
				if err != nil {
					return "", err
				}
				fps = clampFps(p.FPS, defaultFps)
			}

			dataURI, err := video.DataURI(out)
			if err != nil {
				return "", fmt.Errorf("%s 无法作为视频送入上下文:%v", name, err)
			}
			sizeKB := fileSizeKB(out)
			desc := fmt.Sprintf("%s(时长约 %.1fs,%s,fps %s,%d KB)", name, duration, videoGeometryLabel(ctx, tool, out), formatFpsShort(fps), sizeKB)
			if rawSec > float64(video.MaxDurationSec)+0.5 {
				desc += fmt.Sprintf(";素材原长 %.0fs,超过单次 %d 秒上限,只分析了前 %d 秒",
					rawSec, video.MaxDurationSec, video.MaxDurationSec)
			}

			// 当前模型能直接看视频:把视频附带进本轮上下文
			if agent.VideoCapable(ctx) {
				ok := agent.AttachVideo(ctx, agent.VisionVideo{
					DataURI: dataURI, Name: name, FPS: fps, DurationSec: duration,
				})
				if !ok {
					return fmt.Sprintf("本轮已附加 %d 个视频,达到单轮上限,%s 未能附加到上下文。"+
						"请先分析已经看到的视频;若确实还要看这段,请在后续轮次重新调用 view_video。",
						agent.MaxAttachedVideos, name), nil
				}
				return fmt.Sprintf("已把视频 %s 附加到你的上下文(本轮可见),请直接观看视频内容。", desc), nil
			}
			// 不能看视频:交给视频代看模型,要求模型说明想知道什么
			prompt := strings.TrimSpace(p.Prompt)
			if prompt == "" {
				return "", fmt.Errorf("当前模型不支持视频输入,必须传 prompt 说明想从视频中获取什么信息(如「描述画面与动作」),由视频代看模型代看")
			}
			host := agent.HostFrom(ctx)
			if host == nil {
				return "", fmt.Errorf("视频代看能力不可用(宿主未就绪)")
			}
			text, err := host.VideoDescribe(ctx, dataURI, fps, prompt)
			if err != nil {
				// 视频代看失败(超时 / 上游不认 video_url):降级为抽帧交读图模型。
				// 代看依赖上游支持 video_url 且动辄几十秒(历史 3 次里 2 次失败),
				// 而读图能力几乎总可用——降级能把这一轮捞回来,而不是白跑一次。
				if alt, aerr := describeVideoByFrames(ctx, tool, out, workDir, prompt); aerr == nil && strings.TrimSpace(alt) != "" {
					return fmt.Sprintf("视频 %s 的视频代看失败(%v),已改为抽取关键帧交读图模型,结论如下:\n%s", desc, err, alt), nil
				}
				return "", err
			}
			return fmt.Sprintf("视频 %s 已由视频代看模型查看,结论如下:\n%s", desc, text), nil
		},
	})
}

// videoFallbackFrames 降级抽帧最多几张:读图模型每张要一次请求,
// 6 张足够覆盖开头/中段/结尾,再多只是多烧时间和额度。
const videoFallbackFrames = 6

// evenlyPickFrames 从按时间排序的帧列表里均匀取最多 n 张;
// 帧数不足 n 张时原样返回(不会补、不会重排)。
// 只留开头几帧会漏掉视频后半段的信息,所以按步长均匀跳选。
func evenlyPickFrames(files []string, n int) []string {
	if n <= 0 || len(files) <= n {
		return files
	}
	step := float64(len(files)) / float64(n)
	pick := make([]string, 0, n)
	for i := 0; i < n; i++ {
		pick = append(pick, files[int(float64(i)*step)])
	}
	return pick
}

// describeVideoByFrames 视频代看失败时的降级路径:均匀抽帧后逐张交给「读图模型」,
// 把各帧结论按时间顺序拼成一段文本。
//
// 为什么值得降级:view_video 的代看分支依赖上游支持 video_url,历史 3 次调用里
// 2 次失败(context deadline exceeded / 参数非法)。失败一次就让整轮白跑,
// 而抽帧 + 读图在几乎所有配置下都能work。
func describeVideoByFrames(ctx context.Context, tool video.Tool, src, workDir, prompt string) (string, error) {
	host := agent.HostFrom(ctx)
	if host == nil {
		return "", fmt.Errorf("宿主未就绪")
	}
	info, err := tool.Probe(ctx, src)
	if err != nil || info.Duration <= 0 {
		return "", fmt.Errorf("无法探测视频时长")
	}
	// 按「总共只出 videoFallbackFrames 张」反推帧率,夹到 0.1~2:
	// 短视频至少也抽到首帧,长视频不至于抽上百张。
	fps := float64(videoFallbackFrames) / info.Duration.Seconds()
	if fps < 0.1 {
		fps = 0.1
	}
	if fps > 2 {
		fps = 2
	}
	dir := filepath.Join(workDir, "fallback_frames")
	files, _, _, err := tool.ExtractFrames(ctx, src, dir, fps)
	if err != nil {
		return "", err
	}
	files = evenlyPickFrames(files, videoFallbackFrames)
	var parts []string
	for i, f := range files {
		data, rerr := os.ReadFile(f)
		if rerr != nil {
			continue
		}
		q := fmt.Sprintf("%s\n(这是该视频的第 %d/%d 张抽样帧:先客观描述这一帧的画面,再回答上面的问题)",
			prompt, i+1, len(files))
		desc, derr := host.VisionDescribe(ctx, encodeImageDataURI("image/jpeg", data), q)
		if derr != nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("[第 %d/%d 帧] %s", i+1, len(files), strings.TrimSpace(desc)))
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("抽帧后没有得到任何读图结论")
	}
	return strings.Join(parts, "\n\n"), nil
}

// normalizeFromVideo 把视频规范成 480P 的 mp4:path 模式下走这里。
// fps 未显式指定时用设置中的默认帧率;返回展示名、转码后时长(秒)、
// 素材原时长(秒,超上限时用于告知截断;探测失败为 0)、错误。
func normalizeFromVideo(ctx context.Context, tool video.Tool, src string, fps, defaultFps float64, out string) (string, float64, float64, error) {
	full, err := resolveInWorkspace(ctx, src)
	if err != nil {
		return "", 0, 0, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", 0, 0, err
	}
	if info.IsDir() {
		return "", 0, 0, fmt.Errorf("%s 是目录,不是视频", src)
	}
	if !video.IsVideoExt(full) {
		return "", 0, 0, fmt.Errorf("%s 不是常见视频格式(支持 mp4/mov/mkv/webm/avi 等);若是图片请改用 view_image 或 images 模式", src)
	}
	fps = clampFps(fps, defaultFps)
	name := relToWorkspace(ctx, full)
	rawSec := 0.0
	if probed, perr := tool.Probe(ctx, full); perr == nil {
		rawSec = probed.Duration.Seconds()
	}
	if err := tool.NormalizeVideo(ctx, full, out, fps); err != nil {
		return "", 0, 0, err
	}
	duration := 0.0
	if probed, perr := tool.Probe(ctx, out); perr == nil {
		duration = probed.Duration.Seconds()
	}
	if duration <= 0 && rawSec > 0 {
		// 转码后探不到时长:退化为「素材时长夹到上限」的估值
		duration = math.Min(rawSec, float64(video.MaxDurationSec))
	}
	return name, duration, rawSec, nil
}

// clampFps 把帧率夹到 0.1~10;未指定(<=0)时用设置中的默认值。
func clampFps(fps, fallback float64) float64 {
	if fps <= 0 {
		fps = fallback
	}
	if fps <= 0 {
		fps = defaultVideoFps
	}
	return normalizeVideoFps(fps)
}

// composeFromImages 把一组连续图片按 interval 合成 480P mp4:images 模式下走这里。
// 返回展示名(首帧路径 + 张数)、合成后时长(秒,已按 MaxDurationSec 截断)、
// 素材原时长(帧数 × interval)、错误。
func composeFromImages(ctx context.Context, tool video.Tool, images []string, interval float64, workDir, out string) (string, float64, float64, error) {
	if len(images) < 2 {
		return "", 0, 0, fmt.Errorf("images 至少需要 2 张连续图片帧(当前 %d 张)", len(images))
	}
	if len(images) > video.MaxFrames {
		return "", 0, 0, fmt.Errorf("images 一次最多 %d 张(当前 %d 张),请先挑选关键帧或调大 interval", video.MaxFrames, len(images))
	}
	interval = normalizeInterval(interval)
	dir := filepath.Join(workDir, "frames")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, 0, err
	}
	var firstName string
	for i, p := range images {
		full, err := resolveInWorkspace(ctx, p)
		if err != nil {
			return "", 0, 0, err
		}
		dst := filepath.Join(dir, fmt.Sprintf("f_%05d.jpg", i+1))
		if err := writeFrameJPEG(full, dst, video.MaxHeight); err != nil {
			return "", 0, 0, fmt.Errorf("第 %d 帧 %s 无法读取:%v", i+1, p, err)
		}
		if i == 0 {
			firstName = relToWorkspace(ctx, full)
		}
	}
	frames, err := listJPEGFrames(dir)
	if err != nil {
		return "", 0, 0, err
	}
	if err := tool.ComposeImages(ctx, frames, out, interval); err != nil {
		return "", 0, 0, err
	}
	rawSec := float64(len(frames)) * interval
	return fmt.Sprintf("%s 等 %d 帧", firstName, len(frames)), math.Min(rawSec, float64(video.MaxDurationSec)), rawSec, nil
}

// writeFrameJPEG 读取一张图片,超过高度上限时等比缩小,统一重编码为 JPEG 写到 dst。
// 统一格式与尺寸是为了让 ffmpeg 的 image2 序列输入稳定(混格式/混尺寸会直接失败)。
func writeFrameJPEG(src, dst string, maxHeight int) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return fmt.Errorf("无法解码为图片(支持 PNG/JPEG/GIF)")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return fmt.Errorf("图片尺寸无效")
	}
	out := img
	if h > maxHeight {
		dw := int(float64(w)*float64(maxHeight)/float64(h) + 0.5)
		if dw%2 != 0 {
			dw++
		}
		out = resizeImage(img, dw, maxHeight, true) // 合成白底:JPEG 无 alpha
	}
	of, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer of.Close()
	return jpeg.Encode(of, out, &jpeg.Options{Quality: viewImageJPEGQuality})
}

// listJPEGFrames 列出合成目录里的帧文件(按文件名即时间序)。
func listJPEGFrames(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jpg") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	return out, nil
}

// videoWorkDir 本次调用专用的临时目录(%AppData%\Felix\temp\video\<对话>-<序号>)。
func videoWorkDir(ctx context.Context) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "temp", "video", fmt.Sprintf("%s-%d", safeConvID(agent.ConvId(ctx)), time.Now().UnixNano()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// normalizeInterval 帧间隔兜底:非法/空 → 1 秒,夹到 0.02~10 秒。
func normalizeInterval(sec float64) float64 {
	if sec <= 0 {
		return 1
	}
	if sec < 0.02 {
		return 0.02
	}
	if sec > 10 {
		return 10
	}
	return sec
}

// videoGeometryLabel 从已生成的视频里读宽高,拼成「宽度×高度」文本(读不到就返回 ≤480P)。
func videoGeometryLabel(ctx context.Context, tool video.Tool, path string) string {
	if info, err := tool.Probe(ctx, path); err == nil && info.Width > 0 && info.Height > 0 {
		return fmt.Sprintf("%d×%d", info.Width, info.Height)
	}
	return "≤480P"
}

// fileSizeKB 文件大小(KB)。
func fileSizeKB(path string) int64 {
	if info, err := os.Stat(path); err == nil {
		return info.Size() >> 10
	}
	return 0
}

// formatFpsShort 帧率文本(2 → "2",0.5 → "0.5")。
func formatFpsShort(fps float64) string {
	s := fmt.Sprintf("%.2f", fps)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}
