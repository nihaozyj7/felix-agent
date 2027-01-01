package main

import (
	"net"
	"net/url"
	"strings"
	"testing"
)

// stubFirewall 让测试不碰真实防火墙(会弹 UAC、改系统规则)
func stubFirewall(t *testing.T) {
	t.Helper()
	ensure, allowed := firewallEnsure, firewallAllowed
	firewallEnsure = func() error { return nil }
	firewallAllowed = func() bool { return true }
	t.Cleanup(func() { firewallEnsure, firewallAllowed = ensure, allowed })
}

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
	stubFirewall(t)
	a := newTestApp(t)

	first, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	if len(first.URLs) == 0 {
		t.Fatal("开启后应给出访问链接")
	}
	tok1 := mobileTokenOf(t, first.URLs[0])
	if tok1 == "" {
		t.Fatalf("开启后链接应带口令, got %q", first.URLs[0])
	}
	if got := a.GetMobileWebStatus().URLs; len(got) == 0 || got[0] != first.URLs[0] {
		t.Fatalf("运行中的链接应等于开启返回值: got %v want %q", got, first.URLs[0])
	}

	if _, err := a.UpdateMobileWeb(false); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}
	if got := a.GetMobileWebStatus().URLs; len(got) != 0 {
		t.Fatalf("关闭后不应再有访问链接, got %v", got)
	}
	if cfg := a.loadSettings(); cfg.MobileWebEnabled || cfg.MobileWebToken != "" {
		t.Fatalf("关闭后设置里应关掉服务并清掉口令, got enabled=%v token=%q", cfg.MobileWebEnabled, cfg.MobileWebToken)
	}

	second, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("再次开启失败: %v", err)
	}
	if tok2 := mobileTokenOf(t, second.URLs[0]); tok2 == "" || tok2 == tok1 {
		t.Fatalf("关闭后再开启应换新口令: 旧 %q 新 %q", tok1, tok2)
	}
}

// TestMobileWebSurvivesRestart 没关过服务就重启程序:口令与端口沿用,链接保持不变。
func TestMobileWebSurvivesRestart(t *testing.T) {
	isolateAppData(t)
	t.Cleanup(mobileWeb.stop)
	stubFirewall(t)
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
	if got := a.GetMobileWebStatus().URLs; len(got) == 0 || got[0] != first.URLs[0] {
		t.Fatalf("重启后访问链接应保持不变: got %v want %q", got, first.URLs[0])
	}
	if got := mobileTokenOf(t, a.GetMobileWebStatus().URLs[0]); got == "" {
		t.Fatal("重启后口令不应丢失")
	}
}

// TestMobileWebWarnsWhenFirewallBlocked 防火墙没放行时要给出提示(服务本身照样跑)。
func TestMobileWebWarnsWhenFirewallBlocked(t *testing.T) {
	isolateAppData(t)
	t.Cleanup(mobileWeb.stop)
	stubFirewall(t)
	firewallAllowed = func() bool { return false }
	a := newTestApp(t)

	st, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	if len(st.URLs) == 0 {
		t.Fatal("开启后应给出访问链接")
	}
	if st.Warning == "" || !strings.Contains(st.Warning, "防火墙") {
		t.Fatalf("防火墙未放行时应提示, got %q", st.Warning)
	}
}

// TestMobileWebFirewallEnsuredOnStart 服务拉起时要尝试放行防火墙(否则手机访问不到)
func TestMobileWebFirewallEnsuredOnStart(t *testing.T) {
	isolateAppData(t)
	t.Cleanup(mobileWeb.stop)
	stubFirewall(t)
	calls := 0
	firewallEnsure = func() error { calls++; return nil }
	a := newTestApp(t)

	if _, err := a.UpdateMobileWeb(true); err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	if calls != 1 {
		t.Fatalf("开启服务时应尝试放行防火墙一次, got %d", calls)
	}
}

// TestMobileWebPageShowsReplyIndicator 手机页面要带「正在回复」指示:等待 AI 回复期间不能毫无反馈。
func TestMobileWebPageShowsReplyIndicator(t *testing.T) {
	page, err := mobilePage.ReadFile("frontend/mobile/index.html")
	if err != nil {
		t.Fatalf("读不到内嵌的移动端页面: %v", err)
	}
	s := string(page)
	for _, want := range []string{"Felix 正在回复", "streaming", "typing"} {
		if !strings.Contains(s, want) {
			t.Fatalf("移动端页面缺少「等待回复」相关标记 %q", want)
		}
	}
}

// TestRankLANIPs 局域网地址排序:私有网段 + 物理网卡优先,排除 TUN 保留段。
func TestRankLANIPs(t *testing.T) {
	cands := []lanCandidate{
		{ip: net.ParseIP("198.18.0.1").To4(), name: "Meta"},      // 代理 TUN 网卡,应被剔除
		{ip: net.ParseIP("169.254.245.36").To4(), name: "以太网 2"}, // 链路本地,应被剔除
		{ip: net.ParseIP("10.8.0.5").To4(), name: "vEthernet (WSL)"},
		{ip: net.ParseIP("192.168.1.2").To4(), name: "WLAN"},
		{ip: net.ParseIP("100.100.10.7").To4(), name: "Tailscale"}, // CGNAT,应被剔除
		{ip: net.ParseIP("192.168.1.2").To4(), name: "WLAN"},       // 重复项
		{ip: net.ParseIP("203.0.113.9").To4(), name: "以太网"},
	}
	got := rankLANIPs(cands, "198.18.0.1")
	if len(got) != 3 {
		t.Fatalf("应剩 3 个可用地址, got %v", got)
	}
	if got[0] != "192.168.1.2" {
		t.Fatalf("物理网卡的私有地址应排最前, got %v", got)
	}
	if got[len(got)-1] != "203.0.113.9" {
		t.Fatalf("公网地址应排最后, got %v", got)
	}
}

// TestUsableLANIP 各种地址的可用性判定
func TestUsableLANIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"192.168.1.2", true},
		{"10.0.0.3", true},
		{"172.16.5.9", true},
		{"127.0.0.1", false},
		{"169.254.10.20", false},
		{"198.18.0.1", false},
		{"198.19.1.1", false},
		{"100.64.0.9", false},
		{"0.0.0.0", false},
		{"224.0.0.1", false},
		{"::1", false},
	}
	for _, c := range cases {
		if got := usableLANIP(net.ParseIP(c.ip)); got != c.want {
			t.Errorf("usableLANIP(%s) = %v, want %v", c.ip, got, c.want)
		}
	}
}

// TestMobileWebURLsUseLANAddress 链接里落的是可用的局域网地址,而不是回环或 TUN 地址
func TestMobileWebURLsUseLANAddress(t *testing.T) {
	isolateAppData(t)
	t.Cleanup(mobileWeb.stop)
	stubFirewall(t)
	a := newTestApp(t)
	st, err := a.UpdateMobileWeb(true)
	if err != nil {
		t.Fatalf("开启失败: %v", err)
	}
	for _, link := range st.URLs {
		u, err := url.Parse(link)
		if err != nil {
			t.Fatalf("链接不可解析: %q (%v)", link, err)
		}
		ip := net.ParseIP(u.Hostname())
		if ip == nil || !usableLANIP(ip) {
			t.Fatalf("链接里的地址应是可用的局域网地址: %q", link)
		}
	}
}
