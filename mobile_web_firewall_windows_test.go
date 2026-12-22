//go:build windows

package main

import (
	"regexp"
	"testing"
)

// TestFirewallRuleName 规则名要纯 ASCII 无空格(netsh 参数不用加引号),且随 exe 路径变化。
func TestFirewallRuleName(t *testing.T) {
	a := firewallRuleName(`C:\Program Files\Felix\felix.exe`)
	b := firewallRuleName(`C:\other\felix.exe`)
	if !regexp.MustCompile(`^[A-Za-z0-9-]+$`).MatchString(a) {
		t.Fatalf("规则名应是纯 ASCII 无空格: %q", a)
	}
	if a == b {
		t.Fatalf("不同路径应得不同规则名: %q == %q", a, b)
	}
	if a != firewallRuleName(`c:\program files\felix\felix.exe`) {
		t.Fatal("规则名应忽略路径大小写")
	}
}
