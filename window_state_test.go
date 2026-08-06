//go:build windows

package main

import "testing"

func TestVisibleRatio(t *testing.T) {
	// 主屏工作区:1920x1080
	works := []rect{{Left: 0, Top: 0, Right: 1920, Bottom: 1080}}

	cases := []struct {
		name string
		win  rect
		want float64
	}{
		{"完全在屏幕内", rect{100, 100, 1100, 700}, 1.0},
		{"完全在屏幕外(右侧)", rect{2000, 100, 3000, 700}, 0.0},
		{"完全在屏幕外(上方)", rect{100, -900, 1100, -100}, 0.0},
		// 窗口 x:[960,2880] 宽 1920,与屏幕交集 x:[960,1920] 宽 960 → 50%
		{"一半在屏幕内", rect{960, 0, 2880, 1080}, 0.5},
		// 窗口 x:[1900,2900] 宽 1000,与屏幕交集宽 20 → 2%
		{"小部分在屏幕内", rect{1900, 0, 2900, 1080}, 0.02},
	}
	for _, c := range cases {
		got := visibleRatio(c.win, works)
		if got < c.want-0.001 || got > c.want+0.001 {
			t.Errorf("%s: visibleRatio = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestVisibleRatioMultiMonitor(t *testing.T) {
	// 双屏:主屏 0,0-1920x1080;副屏在右侧 1920,0-1920x1080
	works := []rect{
		{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		{Left: 1920, Top: 0, Right: 3840, Bottom: 1080},
	}
	// 窗口横跨主副屏(x:[960,2880]):每个屏各占 50% → visibleRatio = 0.5(达到 0.5 阈值,允许恢复)
	win := rect{960, 100, 2880, 700}
	if got := visibleRatio(win, works); got < 0.499 || got > 0.501 {
		t.Errorf("横跨双屏窗口 visibleRatio = %v, want 0.5", got)
	}
	// 窗口完全在副屏
	win2 := rect{2000, 100, 3000, 700}
	if got := visibleRatio(win2, works); got != 1.0 {
		t.Errorf("副屏窗口 visibleRatio = %v, want 1.0", got)
	}
	// 窗口在副屏右侧屏幕外
	win3 := rect{3900, 100, 4900, 700}
	if got := visibleRatio(win3, works); got != 0.0 {
		t.Errorf("屏幕外窗口 visibleRatio = %v, want 0.0", got)
	}
}
