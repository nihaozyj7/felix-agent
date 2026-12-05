package main

import "testing"

// TestWindowBackgroundFollowsTheme 窗口底色必须跟随主题:它是 WebView2 首帧之前
// 唯一可见的东西,颜色与 theme.css 的 --bg 不一致时(如浅色主题配深色底)
// 用户每次启动都会看到一次闪黑。
func TestWindowBackgroundFollowsTheme(t *testing.T) {
	dark := windowBackground("dark")
	light := windowBackground("light")
	if dark.R != 0x1A || dark.G != 0x1B || dark.B != 0x1F || dark.A != 255 {
		t.Errorf("深色底色应为 theme.css 的 --bg #1A1B1F,实际 %+v", dark)
	}
	if light.R != 0xF0 || light.G != 0xF2 || light.B != 0xF5 || light.A != 255 {
		t.Errorf("浅色底色应为 theme.css 的 --bg #F0F2F5,实际 %+v", light)
	}
	// 未设置/非法值按深色处理(与 normalizeSettings 的兜底一致)
	if got := windowBackground(""); got.R != dark.R {
		t.Errorf("空主题应回退深色,实际 %+v", got)
	}
}
