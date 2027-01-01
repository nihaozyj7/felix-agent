//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

/*
 * 移动端 Web 服务的 Windows 防火墙放行。
 *
 * 服务监听在 0.0.0.0 上,手机要连进来还得让 Windows 防火墙放行入站 —— 否则
 * 「本机浏览器打开链接正常、手机一直转圈」。
 * 规则按**程序路径**加(不是按端口):端口被占用时会换端口,按程序放行才管得住。
 * 规则名带 exe 路径的短哈希:换了安装位置会换规则名,不会拿旧路径的规则误判成已放行。
 */

// firewallEnsure 尝试放行入站(无管理员权限时弹一次 UAC);测试里可替换掉
var firewallEnsure = ensureFirewallAllow

// firewallAllowed 只查当前 exe 的放行规则在不在,不弹任何窗口
var firewallAllowed = firewallRulePresent

var firewallMu sync.Mutex

// firewallRuleName 当前 exe 对应的防火墙规则名(纯 ASCII、不含空格,免去 netsh 的引号麻烦)
func firewallRuleName(exe string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(exe)))
	return "Felix-MobileWeb-" + hex.EncodeToString(sum[:3])
}

// ensureFirewallAllow 保证当前 felix.exe 有入站放行规则。
// 已是管理员就直接加;否则通过 UAC 提权弹窗让用户确认一次,之后一直有效。
func ensureFirewallAllow() error {
	firewallMu.Lock()
	defer firewallMu.Unlock()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return err
	}
	rule := firewallRuleName(exe)
	if firewallRuleExists(rule) {
		return nil
	}
	if err := netshAddRule(rule, exe); err == nil {
		return nil
	}
	// 没有管理员权限:netsh 直接提权失败,改用 UAC 弹窗跑一次
	if err := elevateAddRule(rule, exe); err != nil {
		return err
	}
	if !firewallRuleExists(rule) {
		return fmt.Errorf("防火墙规则未生效")
	}
	return nil
}

// firewallRulePresent 该 exe 的放行规则是否已经在(不弹窗)
func firewallRulePresent() bool {
	exe, err := os.Executable()
	if err != nil {
		return true // 查不出来就别误报
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return true
	}
	return firewallRuleExists(firewallRuleName(exe))
}

// hiddenCommand 构造执行 netsh/powershell 的命令。
// 两者都是控制台程序:从 GUI 进程裸 exec.Command 起它们,每次启动都会闪一个黑窗
// (历史坑:移动端服务开启后,每次启动 felix 都闪一下命令行窗口)。
func hiddenCommand(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	hideWindow(cmd)
	return cmd
}

// firewallRuleExists 用 netsh 查规则是否存在(netsh 查规则不需要管理员权限)
func firewallRuleExists(rule string) bool {
	err := hiddenCommand("netsh", "advfirewall", "firewall", "show", "rule", "name="+rule).Run()
	return err == nil
}

// netshAddRule 直接加规则(仅管理员身份下成功)
func netshAddRule(rule, exe string) error {
	return hiddenCommand("netsh", "advfirewall", "firewall", "add", "rule",
		"name="+rule, "dir=in", "action=allow", "protocol=TCP",
		"program="+exe, "enable=yes", "profile=any").Run()
}

// elevateAddRule 通过 UAC 提权加规则(用户点「是」后生效;点「否」返回错误)。
// 规则名带 exe 路径哈希且加之前已查过不存在,不会打出重名条目。
func elevateAddRule(rule, exe string) error {
	argList := fmt.Sprintf(`advfirewall firewall add rule name=%s dir=in action=allow protocol=TCP program="%s" enable=yes profile=any`, rule, exe)
	script := fmt.Sprintf(`$p = Start-Process -FilePath netsh.exe -Verb RunAs -PassThru -Wait -WindowStyle Hidden -ArgumentList '%s'; exit $p.ExitCode`,
		strings.ReplaceAll(argList, "'", "''"))
	if err := hiddenCommand("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).Run(); err != nil {
		return fmt.Errorf("申请防火墙放行失败(需要用户在 UAC 弹窗里点「是」): %w", err)
	}
	return nil
}
