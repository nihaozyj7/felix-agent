package main

import (
	"net/url"
	"testing"
)

// mobileTokenOf 取访问链接里的口令
func mobileTokenOf(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatalf("访问链接不可解析: %q (%v)", link, err)
	}
	return u.Query().Get("token")
}

// TestMobileWebTokenRotatesOnToggle 关闭后再开启必须换新口令(旧链接作废),关闭时口令被清掉。
func TestMobileWebTokenRotatesOnToggle(t *testing.T) {
	isolateAppData(t)
	t.Cleanup(mobileWeb.stop)
	a := newTestApp(t)

	first, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	tok1 := mobileTokenOf(t, first)
	if tok1 == "" {
		t.Fatalf("开启后链接应带口令, got %q", first)
	}
	if got := a.MobileWebURL(); got != first {
		t.Fatalf("运行中的链接应等于开启返回值: got %q want %q", got, first)
	}

	if _, err := a.UpdateMobileWeb(false); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}
	if got := a.MobileWebURL(); got != "" {
		t.Fatalf("关闭后不应再有访问链接, got %q", got)
	}
	if cfg := a.loadSettings(); cfg.MobileWebEnabled || cfg.MobileWebToken != "" {
		t.Fatalf("关闭后设置里应关掉服务并清掉口令, got enabled=%v token=%q", cfg.MobileWebEnabled, cfg.MobileWebToken)
	}

	second, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("再次开启失败: %v", err)
	}
	if tok2 := mobileTokenOf(t, second); tok2 == "" || tok2 == tok1 {
		t.Fatalf("关闭后再开启应换新口令: 旧 %q 新 %q", tok1, tok2)
	}
}

// TestMobileWebSurvivesRestart 没关过服务就重启程序:口令与端口沿用,链接保持不变。
func TestMobileWebSurvivesRestart(t *testing.T) {
	isolateAppData(t)
	t.Cleanup(mobileWeb.stop)
	a := newTestApp(t)

	first, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	port := a.loadSettings().MobileWebPort
	mobileWeb.stop() // 模拟进程退出:服务停了,设置留在盘上

	cfg := a.GetConfig() // 重启后前端拉设置:此时把服务按存下的口令与端口拉起来
	if !cfg.MobileWebEnabled {
		t.Fatal("重启后设置里应仍为开启")
	}
	if cfg.MobileWebPort != port {
		t.Fatalf("重启后应沿用上次端口: got %d want %d", cfg.MobileWebPort, port)
	}
	if got := a.MobileWebURL(); got != first {
		t.Fatalf("重启后访问链接应保持不变: got %q want %q", got, first)
	}
	if got := mobileTokenOf(t, a.MobileWebURL()); got == "" {
		t.Fatal("重启后口令不应丢失")
	}
}
