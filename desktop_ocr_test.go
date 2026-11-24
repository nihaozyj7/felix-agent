package main

/* desktop OCR 层的纯函数测试:输出解析、文字匹配、坐标换算都不碰真实桌面,
 * 可以随 go test 一起跑。真正的 OCR 精度与点按效果只能实机验证。
 */

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// TestParseDesktopOcrOut SnapCpp --ocr 的输出里,只有 `[x,y wxh s=..] 文本` 是数据行。
func TestParseDesktopOcrOut(t *testing.T) {
	out := "load=141ms ocr=359ms lines=3 ok=1\r\n" +
		"[100,200 96x24 s=0.98] 打开文件夹\r\n" +
		"[不是数据行\r\n" +
		"[10,20 5x5 s=0.10] 噪\r\n" +
		"[7,8 9x10 s=0.55]   前后有空格的文字  \r\n"
	lines := parseDesktopOcrOut(out)
	if len(lines) != 3 {
		t.Fatalf("解析出 %d 行,期望 3 行: %+v", len(lines), lines)
	}
	first := lines[0]
	if first.X != 100 || first.Y != 200 || first.W != 96 || first.H != 24 ||
		first.Score != 0.98 || first.Text != "打开文件夹" {
		t.Fatalf("首行解析错: %+v", first)
	}
	if lines[2].Text != "前后有空格的文字" {
		t.Fatalf("文本去空白失败: %q", lines[2].Text)
	}
}

// TestDesktopMatchText 匹配分档(相等 > 含 > 被含)、置信度与面积排序、低分过滤。
func TestDesktopMatchText(t *testing.T) {
	src := &desktopOcrSource{
		OffsetX: 8, OffsetY: 30,
		Lines: []desktopOcrLine{
			{X: 100, Y: 200, W: 96, H: 24, Score: 0.90, Text: "确定并关闭"},
			{X: 100, Y: 300, W: 120, H: 30, Score: 0.95, Text: " 确 定 "},
			{X: 100, Y: 400, W: 60, H: 20, Score: 0.20, Text: "确定"}, // 低分噪声,应被忽略
		},
	}
	hits := desktopMatchText(src, "确定")
	if len(hits) != 1 {
		t.Fatalf("期望只命中「完全相等」那一行,实际 %d 处: %+v", len(hits), hits)
	}
	if !hits[0].Exact {
		t.Fatalf("命中项应标为完全相等")
	}
	// 客户区坐标 = 图片坐标 - 偏移(窗口矩形 → 客户区的左上角差)
	if hits[0].CX != 100+120/2-8 || hits[0].CY != 300+30/2-30 {
		t.Fatalf("坐标换算错: (%d,%d)", hits[0].CX, hits[0].CY)
	}

	// 没有完全相等时退到「含有」档
	hits = desktopMatchText(src, "关闭")
	if len(hits) != 1 || hits[0].Exact || hits[0].Line.Text != "确定并关闭" {
		t.Fatalf("「含有」档匹配错: %+v", hits)
	}

	// 完全无关时不该乱匹配
	if got := desktopMatchText(src, "保存"); len(got) != 0 {
		t.Fatalf("无关文字不应匹配,实际: %+v", got)
	}
}

// TestDesktopMatchTextSameTextPickBiggest 同一段文字出现多处时,优先置信度高、面积大的。
func TestDesktopMatchTextSameTextPickBiggest(t *testing.T) {
	src := &desktopOcrSource{Lines: []desktopOcrLine{
		{X: 0, Y: 0, W: 20, H: 10, Score: 0.70, Text: "文件"},
		{X: 0, Y: 40, W: 80, H: 30, Score: 0.96, Text: "文件"},
	}}
	hits := desktopMatchText(src, "文件")
	if len(hits) != 2 {
		t.Fatalf("期望两处候选,实际 %d", len(hits))
	}
	if hits[0].Line.W != 80 {
		t.Fatalf("首选项应是更可信/面积更大的那个: %+v", hits[0].Line)
	}
}

// TestFormatDesktopOcrFilter ocr 输出的排版:match 过滤与 min_score 阈值都要生效。
func TestFormatDesktopOcrFilter(t *testing.T) {
	src := &desktopOcrSource{
		Desc: "窗口 0x00000001«测试»", ImgW: 400, ImgH: 300,
		ClientW: 390, ClientH: 260, CostNote: "480ms",
		Lines: []desktopOcrLine{
			{X: 10, Y: 20, W: 100, H: 20, Score: 0.99, Text: "确定"},
			{X: 10, Y: 60, W: 100, H: 20, Score: 0.99, Text: "取消"},
			{X: 10, Y: 100, W: 100, H: 20, Score: 0.10, Text: "露"},
		},
	}
	out := formatDesktopOcr(src, desktopParams{MinScore: 0.5})
	if !containsAll(out, "确定", "取消", "客户区相对坐标") {
		t.Fatalf("默认输出缺内容:\n%s", out)
	}
	if containsAll(out, "露") {
		t.Fatalf("低于阈值的行不该出现:\n%s", out)
	}
	out = formatDesktopOcr(src, desktopParams{Match: "取消"})
	if containsAll(out, "确定") || !containsAll(out, "取消") {
		t.Fatalf("match 过滤未生效:\n%s", out)
	}
}

// TestIndentLines batch 的逐步输出要缩进成可读的层级。
func TestIndentLines(t *testing.T) {
	got := indentLines("第一行\n第二行\n", "  ")
	want := "第一行\n  第二行"
	if got != want {
		t.Fatalf("indentLines = %q,期望 %q", got, want)
	}
}

// TestDesktopOcrLive 实机冒烟:真的调 SnapCpp 对前台窗口做一次 OCR,
// 验证「找 exe → 截图 → OCR → 坐标换算 → 文字匹配」整条链路。
// 本机没有 SnapCpp 时跳过(它不是 Go 依赖),所以 CI 里也不会失败。
func TestDesktopOcrLive(t *testing.T) {
	if _, err := desktopSnapCppExe(); err != nil {
		t.Skipf("跳过实机 OCR: %v", err)
	}
	desktopInitDPI()
	w, ok := desktopForegroundWindow()
	if !ok {
		t.Skip("当前没有前台窗口")
	}
	src, err := desktopOcrPrepare(desktopParams{Hwnd: strconv.FormatUint(w.Hwnd, 10)})
	if err != nil {
		t.Fatalf("准备取样失败: %v", err)
	}
	if err := src.run(context.Background()); err != nil {
		t.Fatalf("OCR 失败: %v", err)
	}
	t.Logf("取样 %s(%d×%d),识别 %d 行,耗时 %s", src.Desc, src.ImgW, src.ImgH, len(src.Lines), src.CostNote)
	if len(src.Lines) == 0 {
		t.Fatalf("一行字都没识别出来,链路有问题")
	}
	for i, l := range src.Lines {
		if i >= 6 {
			break
		}
		cx, cy := src.point(l)
		t.Logf("  %d,%d s=%.2f %s", cx, cy, l.Score, l.Text)
	}
	target := src.Lines[0].Text
	hits := desktopMatchText(&src, target)
	if len(hits) == 0 {
		t.Fatalf("已识别出的文字 %q 却匹配不上", target)
	}
	t.Logf("匹配 %q → 客户区 (%d,%d)", target, hits[0].CX, hits[0].CY)
}

// containsAll 包一层,省得每个断言都写 strings.Contains。
func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
