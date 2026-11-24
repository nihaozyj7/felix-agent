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
		{"echo a | del b", 2},   // 管道
		{"echo a && del b", 2},  // && 连续连接符(切出空段被过滤)
		{`echo "a & b"`, 2},     // 引号不保护连接符,实际会执行 b
		{"echo a & echo b", 2},  // 单 & 分隔
		{"echo a^&b", 1},        // ^ 转义 &,视为普通字符
		{"echo a`&b", 1},        // PowerShell 的反引号转义
		{"echo a; del b", 2},    // 分号
		{"echo a\n del b", 2},   // 换行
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
		{`> out.txt`, "", nil}, // 纯重定向 → 无命令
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

func TestDangerousDeleteTarget(t *testing.T) {
	home, _ := os.UserHomeDir()
	bad := []string{"/", `C:\`, "C:", "*", ".", "..", "~", "%USERPROFILE%", home,
		`C:\Windows`, `C:\Program Files`}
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

// yolo 下只剩 desktop 动作免确认;run_command 已由 NoConfirm 处理,不参与。
func TestRunCommandYoloSkipConfirmDesktopOnly(t *testing.T) {
	ws := t.TempDir()
	cmdTool := findBuiltinTool("run_command")
	if cmdTool == nil {
		t.Fatal("run_command 缺失")
	}
	if cmdTool.NoConfirm != true {
		t.Fatal("run_command 应标记 NoConfirm")
	}
	args, _ := json.Marshal(map[string]any{"command": "echo hi"})
	if runCommandYoloSkipConfirm(Settings{PermissionMode: "yolo"}, cmdTool, args, ws) {
		t.Fatal("run_command 不应再走命令级跳过逻辑")
	}
	if desktopTool := findBuiltinTool("desktop"); desktopTool != nil {
		if !runCommandYoloSkipConfirm(Settings{PermissionMode: "yolo"}, desktopTool, args, ws) {
			t.Fatal("yolo 模式下 desktop 应免确认")
		}
		if runCommandYoloSkipConfirm(Settings{PermissionMode: "ask"}, desktopTool, args, ws) {
			t.Fatal("非 yolo 模式 desktop 仍应确认")
		}
	}
}
