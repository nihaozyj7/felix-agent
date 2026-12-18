package main

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

/* ================= command_policy:极危命令黑名单测试 ================= */

func TestSplitCmdSegments(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"echo a", 1},
		{"echo a | del b", 2},  // 管道
		{"echo a && del b", 2}, // && 连续连接符(切出空段被过滤)
		{`echo "a & b"`, 2},    // 引号不保护连接符,实际会执行 b
		{"echo a & echo b", 2}, // 单 & 分隔
		{"echo a^&b", 1},       // ^ 转义 &,视为普通字符
		{"echo a`&b", 1},       // PowerShell 的反引号转义
		{"echo a; del b", 2},   // 分号
		{"echo a\n del b", 2},  // 换行
		{"", 0},
	}
	for _, c := range cases {
		if got := len(splitCmdSegments(c.in)); got != c.want {
			t.Errorf("splitCmdSegments(%q) = %d 段, want %d", c.in, got, c.want)
		}
	}
}

func TestTokenizeSegment(t *testing.T) {
	cases := []struct {
		in   string
		cmd  string
		args []string
	}{
		{`echo "hello world" > out.txt`, "echo", []string{"hello world"}}, // 重定向目标不混入参数
		{`python -c "print(1)"`, "python", []string{"-c", "print(1)"}},
		{`dir /s /b`, "dir", []string{"/s", "/b"}},
		{`> out.txt`, "", nil},                        // 纯重定向 → 无命令
		{`2>err.txt echo hi`, "echo", []string{"hi"}}, // 自含目标的重定向不影响命令
	}
	for _, c := range cases {
		cmd, args := tokenizeSegment(c.in)
		if cmd != c.cmd || !reflect.DeepEqual(args, c.args) {
			t.Errorf("tokenizeSegment(%q) = (%q, %v), want (%q, %v)", c.in, cmd, args, c.cmd, c.args)
		}
	}
}

func TestNormalizeCmdName(t *testing.T) {
	cases := map[string]string{
		"del":                         "del",
		`C:\Windows\System32\del.exe`: "del",
		"/usr/bin/rm":                 "rm",
		"@echo":                       "echo",
		"& Remove-Item":               "remove-item", // PowerShell 的调用运算符
		"Remove-Item":                 "remove-item",
		"PYTHON.EXE":                  "python",
	}
	for in, want := range cases {
		if got := normalizeCmdName(in); got != want {
			t.Errorf("normalizeCmdName(%q) = %q, want %q", in, got, want)
		}
	}
}

// 极度危险的命令必须被拦(口径:一次误操作就不可挽回)。
func TestBlockedCommandBanned(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := []string{
		// 抹盘/分区/引导
		"format C:",
		"diskpart",
		"bcdedit /set {default} safeboot minimal",
		"bootrec /fixmbr",
		"mkfs.ext4 /dev/sdb",
		"dd if=/dev/zero of=/dev/sda",
		"Clear-Disk -Number 1 -RemoveData",
		"vssadmin delete shadows /all",
		// 关机/重启
		"shutdown /s /t 0",
		"shutdown -h now",
		"Stop-Computer",
		"Restart-Computer -Force",
		// 删根/系统目录/用户主目录
		"rm -rf /",
		"rm -rf ~",
		"rm -rf .",
		"rm -rf C:\\",
		"Remove-Item -Recurse -Force C:\\Windows",
		`del /s /q C:\`,
		"rmdir /s /q C:\\Users",
		"rm -rf " + home,
		"rm -rf /tmp/../",
		`Remove-Item C:\Windows\System32\..\.. -Recurse -Force`,
		`rd /s /q C:\foo\..`,
		`del /s /q C:\foo\..`,
		`Remove-Item C:\Windows. -Recurse -Force`,
		`rd /s /q D:\`,
		`Remove-Item D:\ -Recurse -Force`,
		`Remove-Item $env:SystemDrive\ -Recurse -Force`,
		"rm -rf --no-preserve-root /",
		// 删库
		`mysql -e "drop database prod"`,
		"psql -c 'DROP SCHEMA public CASCADE'",
		// 包装器里藏着的危险命令
		`cmd /c del /s /q C:\`,
		`pwsh -Command "Remove-Item C:\ -Recurse -Force"`,
		`bash -c "rm -rf /"`,
		"echo hi; rm -rf /",
		"echo hi | rm -rf /",
	}
	for _, c := range cases {
		if reason := blockedCommand(c); reason == "" {
			t.Errorf("blockedCommand(%q) 应拦截,实际放行", c)
		}
	}
}

// 有风险但影响局部/可恢复的操作不拦:拦了只会让模型反复换写法。
func TestBlockedCommandAllowed(t *testing.T) {
	cases := []string{
		"git status",
		"npm run build",
		"go test ./...",
		"git reset --hard HEAD",
		"git push --force origin main",
		"taskkill /f /im notepad.exe",
		"rm -rf node_modules",
		"rm -rf ./dist",
		"Remove-Item -Recurse -Force ./dist",
		"del /q temp.txt",
		"echo hi > out.txt",
		"shutdown /a", // 取消关机是无害动作
		"Write-Output hello",
		`pwsh -Command "Get-Date"`,
		"cmd /c dir",
		`bash -c "echo hi"`,
		"Get-ChildItem | Select-Object -First 5",
	}
	for _, c := range cases {
		if reason := blockedCommand(c); reason != "" {
			t.Errorf("blockedCommand(%q) 误拦(%s)", c, reason)
		}
	}
}

// 嵌套层数超过上限时 fail-closed:看不清内容就拒绝(从前是放行,`cmd /c` 套五层即可绕过)。
func TestBlockedCommandDeepNestingFailsClosed(t *testing.T) {
	deep := `format C:`
	for i := 0; i < 6; i++ {
		deep = "cmd /c " + deep
	}
	if reason := blockedCommand(deep); reason == "" {
		t.Fatal("嵌套过深应拒绝(无法校验真实内容)")
	}
}

// 管道目标也要判定:`Get-ChildItem C:\Windows | Remove-Item -Recurse -Force`
// 的 Remove-Item 段一个目标都没有,单看本段参数永远放行。
func TestBlockedCommandPipeDeleteTarget(t *testing.T) {
	if reason := blockedCommand(`Get-ChildItem C:\Windows | Remove-Item -Recurse -Force`); reason == "" {
		t.Fatal("管道删除系统目录应被拒绝")
	}
	// 删构建产物照旧放行(口径宁窄不宽)
	if reason := blockedCommand(`Get-ChildItem .\build | Remove-Item -Recurse -Force`); reason != "" {
		t.Fatalf("删构建产物不应被拦: %s", reason)
	}
}

func TestDangerousDeleteTarget(t *testing.T) {
	home, _ := os.UserHomeDir()
	bad := []string{"/", `C:\`, "C:", "*", ".", "..", "~", "%USERPROFILE%", home,
		`C:\Windows`, `C:\Program Files`,
		`C:\foo\..`, `C:\Windows\System32\..\..`, `C:\Windows.`, `D:\`, `d:`, `E:\`,
		`$env:SystemDrive\`, `%SystemDrive%\`, `/tmp/../`}
	good := []string{"", "temp.txt", "./dist", `C:\proj\app\build`, "node_modules", "/tmp/x"}
	for _, s := range bad {
		if !dangerousDeleteTarget(s) {
			t.Errorf("dangerousDeleteTarget(%q) 应为危险", s)
		}
	}
	for _, s := range good {
		if dangerousDeleteTarget(s) {
			t.Errorf("dangerousDeleteTarget(%q) 不应判危险", s)
		}
	}
}

// 命中黑名单时命令不会被执行:错误文本要说清原因并提示不要重试。
// 用 Windows 上不存在的 mkfs 做样本来保证「万一漏拦也不会真跑」。
func TestRunCommandBlacklistBlocksExecution(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	args, _ := json.Marshal(map[string]any{"command": "mkfs.ext4 /dev/sdb", "timeout": 5})
	_, err := runCommand(ctx, args)
	if err == nil {
		t.Fatal("极危命令应被拒绝")
	}
	msg := err.Error()
	for _, want := range []string{"黑名单", "格式化文件系统", "mkfs.ext4"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("拒绝文本缺少 %q,实际:\n%s", want, msg)
		}
	}
}
