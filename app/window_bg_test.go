package main

import "testing"

// TestWindowBackgroundFollowsTheme 窗口底色必须跟随主题:它是 WebView2 首帧之前
// 唯一可见的东西,颜色与 theme.css 的 --bg 不一致时(如浅色主题配深色底)
// 用户每次启动都会看到一次闪黑。
func TestWindowBackgroundFollowsTheme(t *testing.T) {
	dark := windowBackground("dark")
	light := windowBackground("light")
	if dark.R != 0x21 || dark.G != 0x21 || dark.B != 0x29 || dark.A != 255 {
		t.Errorf("深色底色应为 theme.css 的 --bg #212129,实际 %+v", dark)
	}
	if light.R != 0xF0 || light.G != 0xEF || light.B != 0xF3 || light.A != 255 {
		t.Errorf("浅色底色应为 theme.css 的 --bg #F0EFF3,实际 %+v", light)
	}
	// 未设置/非法值按深色处理(与 normalizeSettings 的兜底一致)
	if got := windowBackground(""); got.R != dark.R {
		t.Errorf("空主题应回退深色,实际 %+v", got)
	}
}
