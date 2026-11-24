package main

/* ================= desktop 工具的 OCR / 文字定位层 =================
 *
 * 解决的问题:原来「看界面 → 决定点哪」只能走 shot → 视觉通道 → 模型估坐标,
 * 每一步都是一次模型往返(秒级),坐标还得靠猜。本机装了 SnapCpp(截图/OCR 工具)
 * 时,`SnapCpp --ocr <png>` 能在几百毫秒内把一张窗口截图变成「带像素坐标的文本行」,
 * 于是:
 *
 *   - action=ocr     把界面文字直接读成文本(不走视觉通道,省 token 也省时间)
 *   - click{text}    一次调用完成「识别 → 匹配 → 点中心」,模型不用算坐标
 *   - wait{text}     等到某行文字出现/消失再返回,取代固定 sleep
 *
 * 依赖外部程序:先看环境变量 SNAPCPP_EXE,再在 PATH 里找 SnapCpp.exe。
 * 找不到时只有 OCR 相关用法报错,其余 desktop 动作完全不受影响。
 *
 * 关键约定:喂给 OCR 的是「窗口矩形」截图(PrintWindow 优先),OCR 返回的是图片
 * 像素坐标;这里统一换算成「客户区相对坐标」再对外给出,正好能直接喂给 click。
 */

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// desktopOcrLine 一行 OCR 结果。X/Y/W/H 是所喂图片的像素坐标。
type desktopOcrLine struct {
	X, Y, W, H int
	Score      float64
	Text       string
}

// desktopOcrLineRe SnapCpp --ocr 的行格式:`[823,40 97x85 s=0.16] 文本`
var desktopOcrLineRe = regexp.MustCompile(`^\[(\d+),(\d+) (\d+)x(\d+) s=([0-9.]+)\]\s?(.*)$`)

const (
	// desktopOcrMinScore 低于此置信度的行按噪声丢弃(SnapCpp 对图标/装饰也会给框)。
	desktopOcrMinScore = 0.40
	// desktopOcrMaxLines 单次最多回给模型的行数,避免整屏文字灌满上下文。
	desktopOcrMaxLines = 120
)

/* ---------------- SnapCpp 定位 ---------------- */

var (
	desktopSnapMu   sync.Mutex
	desktopSnapPath string
	desktopSnapAt   time.Time
)

// desktopSnapCppExe 找到可用的 SnapCpp.exe(找不到返回带说明的错误)。
// 结果缓存一分钟:用户可能刚装完就想用,不该卡死到重启进程。
func desktopSnapCppExe() (string, error) {
	desktopSnapMu.Lock()
	defer desktopSnapMu.Unlock()
	if desktopSnapPath != "" && time.Since(desktopSnapAt) < time.Minute {
		return desktopSnapPath, nil
	}
	for _, cand := range desktopSnapCandidates() {
		if cand == "" {
			continue
		}
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			desktopSnapPath, desktopSnapAt = cand, time.Now()
			return cand, nil
		}
	}
	desktopSnapPath, desktopSnapAt = "", time.Now()
	return "", fmt.Errorf("找不到 SnapCpp.exe:desktop 的 OCR/文字定位依赖它(截图+OCR 工具)。" +
		"装好后把它的目录加入 PATH,或设环境变量 SNAPCPP_EXE 指向 exe。")
}

// desktopSnapCandidates SnapCpp.exe 的候选位置(按优先级)。
func desktopSnapCandidates() []string {
	var out []string
	for _, env := range []string{"SNAPCPP_EXE", "SNAPCPP_PATH"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			if st, err := os.Stat(v); err == nil && st.IsDir() {
				out = append(out, filepath.Join(v, "SnapCpp.exe"))
				continue
			}
			out = append(out, v)
		}
	}
	if p, err := exec.LookPath("SnapCpp.exe"); err == nil {
		out = append(out, p)
	}
	// 常见安装位置:安装包默认装到 LocalAppData\Programs 或 Program Files。
	roots := []string{os.Getenv("PROGRAMFILES"), os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")}
	if extra := os.Getenv("SNAPCPP_DIRS"); extra != "" {
		roots = append(roots, strings.Split(extra, string(os.PathListSeparator))...)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		for _, sub := range []string{"SnapCpp", filepath.Join("Programs", "SnapCpp")} {
			out = append(out, filepath.Join(root, sub, "SnapCpp.exe"))
		}
	}
	return out
}

/* ---------------- 跑一次 OCR ---------------- */

// desktopOcrImage 把一张图交给 SnapCpp 做 OCR,返回文本行与耗时说明。
func desktopOcrImage(ctx context.Context, img *image.RGBA) ([]desktopOcrLine, string, error) {
	exe, err := desktopSnapCppExe()
	if err != nil {
		return nil, "", err
	}
	dir, err := os.MkdirTemp("", "felix-desktop-ocr-")
	if err != nil {
		return nil, "", fmt.Errorf("建临时目录失败: %w", err)
	}
	defer os.RemoveAll(dir)

	pngPath := filepath.Join(dir, "capture.png")
	f, err := os.Create(pngPath)
	if err != nil {
		return nil, "", fmt.Errorf("写临时截图失败: %w", err)
	}
	encErr := png.Encode(f, img)
	closeErr := f.Close()
	if encErr != nil {
		return nil, "", fmt.Errorf("写临时截图失败: %w", encErr)
	}
	if closeErr != nil {
		return nil, "", fmt.Errorf("写临时截图失败: %w", closeErr)
	}

	start := time.Now()
	cmd := desktopHiddenCmd(ctx, exe, "--ocr", pngPath)
	out, err := cmd.Output()
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return nil, "", fmt.Errorf("调用 SnapCpp 做 OCR 失败: %v(%s 同目录需有 onnxruntime.dll 与 models\\ocr)", err, exe)
	}
	lines := parseDesktopOcrOut(string(out))
	if len(lines) == 0 {
		// 区分「图里真没字」与「OCR 引擎起不来」:后者第一行会带 ok=0。
		if strings.Contains(string(out), "ok=0") {
			return nil, "", fmt.Errorf("SnapCpp OCR 引擎初始化失败,输出:%s", clipStr(strings.TrimSpace(string(out)), 200))
		}
	}
	return lines, fmt.Sprintf("%dms", elapsed), nil
}

// parseDesktopOcrOut 解析 SnapCpp --ocr 的标准输出(首行是统计,其余是文本行)。
func parseDesktopOcrOut(out string) []desktopOcrLine {
	var lines []desktopOcrLine
	for _, raw := range strings.Split(out, "\n") {
		raw = strings.TrimRight(raw, "\r")
		m := desktopOcrLineRe.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		x, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		w, _ := strconv.Atoi(m[3])
		h, _ := strconv.Atoi(m[4])
		score, _ := strconv.ParseFloat(m[5], 64)
		text := strings.TrimSpace(m[6])
		if text == "" {
			continue
		}
		lines = append(lines, desktopOcrLine{X: x, Y: y, W: w, H: h, Score: score, Text: text})
	}
	return lines
}

/* ---------------- 取样对象:窗口 or 全屏 ---------------- */

// desktopOcrSource 一次 OCR 的取样对象与坐标换算基准。
type desktopOcrSource struct {
	Hwnd     uint64
	Window   desktopWindow
	OffsetX  int // 图片像素坐标 → 客户区相对坐标(或屏幕坐标)的偏移
	OffsetY  int
	Full     bool
	Desc     string
	ClientW  int
	ClientH  int
	ImgW     int
	ImgH     int
	Lines    []desktopOcrLine
	CostNote string
}

// desktopOcrSource 准备取样对象(不实际截图):hwnd 为空表示全屏。
func desktopOcrPrepare(p desktopParams) (desktopOcrSource, error) {
	if strings.TrimSpace(p.Hwnd) == "" {
		return desktopOcrSource{Full: true, Desc: "全屏"}, nil
	}
	hwnd, err := desktopHwnd(p.Hwnd)
	if err != nil {
		return desktopOcrSource{}, err
	}
	w, ok := desktopWindowByHwnd(hwnd)
	if !ok {
		return desktopOcrSource{}, fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	return desktopOcrSource{
		Hwnd:    hwnd,
		Window:  w,
		OffsetX: w.Client.X - w.Rect.X,
		OffsetY: w.Client.Y - w.Rect.Y,
		Desc:    fmt.Sprintf("窗口 0x%08X«%s»", hwnd, clipStr(w.Title, 30)),
		ClientW: w.Client.W,
		ClientH: w.Client.H,
	}, nil
}

// run 截图 + OCR,把文本行换算到客户区相对坐标(全屏时保持屏幕坐标)。
func (s *desktopOcrSource) run(ctx context.Context) error {
	var (
		img *image.RGBA
		err error
	)
	if s.Full {
		img, err = desktopCaptureScreen()
	} else {
		img, err = desktopCaptureWindow(s.Hwnd)
	}
	if err != nil {
		return err
	}
	lines, note, err := desktopOcrImage(ctx, img)
	if err != nil {
		return err
	}
	s.ImgW, s.ImgH = img.Bounds().Dx(), img.Bounds().Dy()
	s.Lines = lines
	s.CostNote = note
	return nil
}

// point 某行文字的中心点(已换算)。全屏时为屏幕坐标。
func (s *desktopOcrSource) point(l desktopOcrLine) (int, int) {
	return l.X + l.W/2 - s.OffsetX, l.Y + l.H/2 - s.OffsetY
}

// header 给模型看的取样说明(坐标语义必须写清楚,否则模型会把屏幕坐标当客户区坐标用)。
func (s *desktopOcrSource) header() string {
	coord := "客户区相对坐标(可直接用于 click 的 x,y)"
	if s.Full {
		coord = "屏幕绝对坐标(只能用来判断内容,点击仍需换算到目标窗口客户区)"
	}
	return fmt.Sprintf("取样 %s(%d×%d 像素);下列坐标是%s", s.Desc, s.ImgW, s.ImgH, coord)
}

/* ---------------- 文字匹配(click{text} / wait{text} 共用) ---------------- */

// desktopTextHit 一次文字匹配结果。
type desktopTextHit struct {
	Line   desktopOcrLine
	CX, CY int // 客户区相对坐标中心
	Exact  bool
	Rank   int
}

// desktopNormText 匹配用的归一化:去掉所有空白与常见标点变体差异。
func desktopNormText(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Join(strings.Fields(s), "")
}

// desktopMatchText 在 OCR 行里找 target。
//
// 分档:完全相等 > 含有 > 被含有。同档内优先 OCR 置信度高、面积大(面积大更像
// 按钮/菜单项而不是图标旁边的碎字)。返回全部同档候选,由调用方决定歧义处理。
func desktopMatchText(src *desktopOcrSource, target string) []desktopTextHit {
	want := desktopNormText(target)
	if want == "" {
		return nil
	}
	var hits []desktopTextHit
	best := 0
	for _, l := range src.Lines {
		if l.Score < desktopOcrMinScore {
			continue
		}
		got := desktopNormText(l.Text)
		if got == "" {
			continue
		}
		rank := 0
		switch {
		case got == want:
			rank = 3
		case strings.Contains(got, want):
			rank = 2
		case len(got) >= 2 && strings.Contains(want, got):
			rank = 1
		}
		if rank == 0 {
			continue
		}
		cx, cy := src.point(l)
		hits = append(hits, desktopTextHit{Line: l, CX: cx, CY: cy, Exact: rank == 3, Rank: rank})
		if rank > best {
			best = rank
		}
	}
	if len(hits) == 0 {
		return nil
	}
	kept := hits[:0]
	for _, h := range hits {
		if h.Rank == best {
			kept = append(kept, h)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		ai := kept[i].Line.W * kept[i].Line.H
		aj := kept[j].Line.W * kept[j].Line.H
		if kept[i].Line.Score != kept[j].Line.Score {
			return kept[i].Line.Score > kept[j].Line.Score
		}
		return ai > aj
	})
	return kept
}

// desktopOcrCandidatesHint 没匹配上时给模型看的东西:最像的几行,便于换个词再试。
func desktopOcrCandidatesHint(src *desktopOcrSource, target string) string {
	type scored struct {
		l     desktopOcrLine
		score float64
	}
	var scoredList []scored
	want := []rune(desktopNormText(target))
	for _, l := range src.Lines {
		if l.Score < desktopOcrMinScore {
			continue
		}
		got := desktopNormText(l.Text)
		// 粗相似度:公共字符数 / 目标长度(只用来排序,不参与匹配判定)
		common := 0
		for _, r := range want {
			for _, g := range got {
				if r == g {
					common++
					break
				}
			}
		}
		score := float64(common)/float64(len(want)) + l.Score*0.2
		scoredList = append(scoredList, scored{l: l, score: score})
	}
	sort.SliceStable(scoredList, func(i, j int) bool { return scoredList[i].score > scoredList[j].score })
	var b strings.Builder
	b.WriteString("界面上最接近的几行(可换词重试):")
	for i, s := range scoredList {
		if i >= 8 {
			break
		}
		cx, cy := src.point(s.l)
		fmt.Fprintf(&b, "\n  %d,%d %s", cx, cy, clipStr(s.l.Text, 40))
	}
	return b.String()
}

/* ---------------- 输出排版 ---------------- */

// formatDesktopOcr 把 OCR 结果排成模型好读、且能直接抄坐标的文本。
func formatDesktopOcr(src *desktopOcrSource, p desktopParams) string {
	minScore := p.MinScore
	if minScore <= 0 {
		minScore = desktopOcrMinScore
	}
	match := strings.TrimSpace(p.Match)
	var (
		kept    []desktopOcrLine
		dropped int
	)
	for _, l := range src.Lines {
		if l.Score < minScore {
			continue
		}
		if match != "" && !strings.Contains(desktopNormText(l.Text), desktopNormText(match)) {
			continue
		}
		kept = append(kept, l)
	}
	dropped = len(src.Lines) - len(kept)

	var b strings.Builder
	fmt.Fprintf(&b, "%s;识别 %d 行 → 显示 %d 行(阈值 %.2f,OCR 耗时 %s)。",
		src.header(), len(src.Lines), lenAtMost(kept, desktopOcrMaxLines), minScore, src.CostNote)
	if match != "" {
		fmt.Fprintf(&b, "已按「%s」筛选。", match)
	}
	for i, l := range kept {
		if i >= desktopOcrMaxLines {
			fmt.Fprintf(&b, "\n...还有 %d 行未显示(可用 match 缩小范围)", len(kept)-desktopOcrMaxLines)
			break
		}
		cx, cy := src.point(l)
		fmt.Fprintf(&b, "\n%d,%d %dx%d s=%.2f %s", cx, cy, l.W, l.H, l.Score, clipStr(l.Text, 100))
	}
	if len(kept) == 0 && dropped > 0 {
		fmt.Fprintf(&b, "\n(没有超过阈值的文字;传 min_score:0.2 可放宽)")
	}
	return b.String()
}

// lenAtMost 用来在标题里报告真实显示行数(不超过上限)。
func lenAtMost[T any](list []T, max int) int {
	if len(list) > max {
		return max
	}
	return len(list)
}
