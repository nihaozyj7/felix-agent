package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

/* ================= command_policy:危险模式识别测试 ================= */

func TestSplitCmdSegments(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"echo a", 1},
		{"echo a | del b", 2},   // 管道
		{"echo a && del b", 2},  // && 连续连接符(切出空段被过滤)
		{`echo "a & b"`, 2},     // cmd 语义:引号不保护 &,实际会执行 b
		{"echo a & echo b", 2},  // 单 & 分隔
		{"echo a^&b", 1},        // ^ 转义 &,视为普通字符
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
		"del":                        "del",
		`C:\Windows\System32\del.exe`: "del",
		"/usr/bin/rm":                "rm",
		"@echo":                      "echo",
		"Remove-Item":                "remove-item",
		"PYTHON.EXE":                 "python",
	}
	for in, want := range cases {
		if got := normalizeCmdName(in); got != want {
			t.Errorf("normalizeCmdName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassifyCommand(t *testing.T) {
	ws := t.TempDir()
	low := []string{
		"dir",
		"git status",
		`git commit -am "fix bug"`,
		"npm install axios",
		"python test.py",
		"go test ./...",
		"git diff",
		"cd ..", // cd 只读豁免
		`echo C:\Windows`, // echo 打印路径无害
		"echo hi > out.txt", // 重定向到工作区内文件
		`node .\script.js`, // 工作区内相对路径
		"2>&1 echo hi", // 重定向转接,命令本身低危
		// 包装器的可靠低危形态(无选项,脚本明确且低危)
		"cmd /c dir",
		`bash -c "echo hi"`,
		`powershell -Command "Get-Date"`,
		"ssh host ls", // host 后脚本低危
		"ssh host",    // 无脚本
		"wsl echo hi",
		"docker ps",             // 非执行形态
		"docker exec web echo hi",
		"kubectl exec pod -- echo hi",
	}
	high := []string{
		"del /q temp.txt",
		"Remove-Item -Recurse -Force x",
		"rm -rf temp",
		"git push --force origin main",
		"git reset --hard HEAD",
		"git clean -fd",
		"git checkout -- .",
		"npm publish",
		"pip uninstall requests",
		"docker system prune -f",
		"docker rm -f web",
		"taskkill /f /im notepad.exe",
		"mysql -e \"DROP DATABASE x\"",
		"reg delete HKLM\\Software\\X",
		"mkfs.ext4 /dev/sdb",
		"echo hi | rm -rf /tmp", // 管道第二段命中
		`python C:\Windows\evil.py`, // 工作区外绝对路径
		"echo hi > C:\\Windows\\evil.txt", // 重定向越界
		"git -C .. status", // .. 越界
		// review 回归:cmd 引号不保护连接符 / shell 包装器 / 纯重定向 / 根路径
		`echo "x & rm -rf /tmp"`, // 引号内 & 在 cmd 中会执行 rm
		"cmd /c del /q temp.txt", // 包装器绕过
		`powershell -Command "Remove-Item C:\Windows\x"`,
		`bash -c "rm -rf /tmp"`,
		`> C:\Windows\evil.txt`, // 纯重定向段(无命令名)
		// review 二轮:带引号重定向目标 / docker exec / wsl / %变量 / find
		`echo hi > "C:\Windows\evil.txt"`, // 引号包裹的重定向目标
		"docker exec web rm -rf /data",   // docker exec 内命令
		"wsl rm -rf /tmp",                // wsl 脚本提取
		"ssh host rm -rf /tmp",           // ssh:host 后才是脚本
		"kubectl exec pod -- rm -rf /data", // kubectl exec
		"copy %TEMP%\\x.txt .",           // %VAR% 无法验证
		"find . -delete",                 // find 删除
		"find . -exec rm {} \\;",
		// review 三轮:带选项的包装器无法可靠定位命令起点 → 一律高危
		`ssh -L 8080:localhost:80 host rm -rf /tmp`,
		`ssh -p 2222 host "rm -rf /tmp"`,
		"wsl -d Ubuntu rm -rf /tmp",
		"docker exec -e FOO=bar web rm -rf /data",
		"kubectl exec -c web pod -- rm -rf /data",
		"bash script.sh", // 执行脚本文件,内容无法静态分析
		"powershell script.ps1",
	}
	for _, c := range low {
		if got := classifyCommand(c, ws); got != CommandRiskLow {
			t.Errorf("classifyCommand(%q) = %v, want LOW", c, got)
		}
	}
	for _, c := range high {
		if got := classifyCommand(c, ws); got != CommandRiskHigh {
			t.Errorf("classifyCommand(%q) = %v, want HIGH", c, got)
		}
	}
}

func TestClassifyCommandArgsEdge(t *testing.T) {
	// 参数缺失 / 非法 JSON / command 为空 → 一律高危(宁可多问)
	ws := t.TempDir()
	if got := classifyCommandArgs(nil, ws); got != CommandRiskHigh {
		t.Errorf("nil args = %v, want HIGH", got)
	}
	if got := classifyCommandArgs(json.RawMessage(`{"timeout":5}`), ws); got != CommandRiskHigh {
		t.Errorf("缺 command = %v, want HIGH", got)
	}
	if got := classifyCommandArgs(json.RawMessage(`{bad`), ws); got != CommandRiskHigh {
		t.Errorf("坏 JSON = %v, want HIGH", got)
	}
	if got := classifyCommandArgs(json.RawMessage(`{"command":""}`), ws); got != CommandRiskHigh {
		t.Errorf("空 command = %v, want HIGH", got)
	}
}

func TestRunCommandYoloSkipConfirm(t *testing.T) {
	tool := findBuiltinTool("run_command")
	if tool == nil {
		t.Fatal("run_command 缺失")
	}
	ws := t.TempDir()
	lowArgs, _ := json.Marshal(map[string]any{"command": "echo hi", "purpose": "x", "impact": "y", "timeout": 5})
	highArgs, _ := json.Marshal(map[string]any{"command": "rm -rf temp", "purpose": "x", "impact": "y", "timeout": 5})
	badArgs := json.RawMessage(`{"timeout":5}`)

	if !runCommandYoloSkipConfirm(Settings{PermissionMode: "yolo"}, tool, lowArgs, ws) {
		t.Fatal("yolo + 低危命令应放行")
	}
	if runCommandYoloSkipConfirm(Settings{PermissionMode: "yolo"}, tool, highArgs, ws) {
		t.Fatal("yolo + 高危命令不应放行")
	}
	if runCommandYoloSkipConfirm(Settings{PermissionMode: "auto"}, tool, lowArgs, ws) {
		t.Fatal("auto 模式应保持全确认")
	}
	if runCommandYoloSkipConfirm(Settings{PermissionMode: "ask"}, tool, lowArgs, ws) {
		t.Fatal("ask 模式应保持全确认")
	}
	if runCommandYoloSkipConfirm(Settings{PermissionMode: "yolo"}, tool, badArgs, ws) {
		t.Fatal("参数缺失应按高危处理,不应放行")
	}
	if other := findBuiltinTool("write_files"); other != nil {
		if runCommandYoloSkipConfirm(Settings{PermissionMode: "yolo"}, other, lowArgs, ws) {
			t.Fatal("非 run_command 工具不受命令风险影响")
		}
	}
}
