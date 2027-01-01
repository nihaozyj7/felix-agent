package main

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

/* ================= command_policy:极危命令闸门测试 ================= */

func TestSplitCmdSegments(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"echo a", 1},
		{"echo a | del b", 2},  // 管道
		{"echo a && del b", 2}, // && 连续连接符(切出空段被过滤)
		{"echo a & echo b", 2}, // 单 & 分隔
		{`echo "a & b"`, 1},    // 引号内的 & 是字面量(cmd / PowerShell 都不当分隔符)
		{`echo 'a; b'`, 1},     // 单引号同理
		{"echo a^&b", 1},       // ^ 转义 &
		{"echo a`&b", 1},       // PowerShell 的反引号转义
		{"echo a; del b", 2},   // 分号
		{"echo a\n del b", 2},  // 换行
		{"", 0},
		// 注释不是命令
		{"# rm -rf /", 0},
		{"echo hi # rm -rf /", 1},
		{"<# format C: #> echo hi", 1},
		{"Remove-Item ./dist # 注释里的 C:\\Windows", 1},
		// 数据正文不是命令
		{"cat > doc.md <<'EOF'\nrm -rf /\nformat C:\nEOF\necho done", 2},
		{"$doc = @\"\nrm -rf /\n\"@\nSet-Content doc.md $doc", 2},
		// 分组边界
		{"if ($x) { Remove-Item C:\\ }", 3},
	}
	for _, c := range cases {
		if got := len(splitCmdSegments(c.in)); got != c.want {
			t.Errorf("splitCmdSegments(%q) = %d 段(%q), want %d", c.in, got, splitCmdSegments(c.in), c.want)
		}
	}
}

// 管道链:只有 | 衔接的下游段才算「目标是上游给的」。
func TestParseCmdSegmentsLink(t *testing.T) {
	segs := parseCmdSegments(`Get-ChildItem C:\Windows | Where-Object { $_ } | Remove-Item; ls`)
	if len(segs) != 5 {
		t.Fatalf("段数 = %d, want 5: %q", len(segs), segs)
	}
	want := []cmdLink{linkBreak, linkPipe, linkGroup, linkPipe, linkBreak}
	for i, w := range want {
		if segs[i].link != w {
			t.Errorf("第 %d 段 %q 的 link = %v, want %v", i, segs[i].text, segs[i].link, w)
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
		`Microsoft.PowerShell.Management\Remove-Item`: "remove-item",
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
	// "Format-Volume -DriveLetter C -Force" 的 UTF-16LE base64
	const encFormatVolume = "RgBvAHIAbQBhAHQALQBWAG8AbAB1AG0AZQAgAC0ARAByAGkAdgBlAEwAZQB0AHQAZQByACAAQwAgAC0ARgBvAHIAYwBlAA=="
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
		// PowerShell 磁盘系列(含管道喂目标、别名与参数写法)
		"Format-Volume -DriveLetter C -Force",
		"Initialize-Disk -Number 0 -PartitionStyle GPT",
		"Remove-Partition -DriveLetter C -Confirm:$false",
		"Set-Disk -Number 0 -PartitionStyle MBR",
		"Get-Disk | Clear-Disk -RemoveData -Confirm:$false",
		"Get-Partition | Remove-Partition",
		"Get-Disk 1 | Format-Volume -FileSystem NTFS -Force",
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
		`Remove-Item -Path "C:\Windows\*" -Recurse -Force`,
		`del /s /q "C:\Users\*"`,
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
		`rm -rf --no-preserve-root node_modules`,
		// 删库(只有数据库客户端的 SQL 才算)
		`mysql -e "drop database prod"`,
		"psql -c 'DROP SCHEMA public CASCADE'",
		`sqlcmd -S localhost -Q "DROP DATABASE test"`,
		`mongosh --eval "db.dropDatabase()"`,
		// 包装器里藏着的危险命令
		`cmd /c del /s /q C:\`,
		`pwsh -Command "Remove-Item C:\ -Recurse -Force"`,
		`powershell -NoProfile -Command "Format-Volume -DriveLetter C"`,
		`bash -c "rm -rf /"`,
		`bash -lc "rm -rf /"`,
		"echo hi; rm -rf /",
		"echo hi | rm -rf /",
		// 脚本块 / 子表达式 / iex / 编码命令
		`if ($ok) { Remove-Item C:\ -Recurse -Force }`,
		`& { format C: }`,
		`iex "Clear-Disk -Number 2 -RemoveData"`,
		`pwsh -EncodedCommand ` + encFormatVolume,
		// 管道外包一层 ForEach-Object
		`Get-ChildItem C:\Windows | ForEach-Object { Remove-Item $_ -Recurse -Force }`,
		// 注释行/注释之后的新语句照旧要拦
		"# 注释\nrm -rf /",
		"Remove-Item ./dist -Recurse # ok\nRemove-Item C:\\Windows -Recurse -Force",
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
		"Get-Disk | Select-Object Number, FriendlyName",
		"Get-Volume | Format-Table -AutoSize",
		// 包装器里是无害输出 / 别的命令
		`pwsh -Command "Write-Output 'format C:'"`,
		`cmd /c "dir & echo Clear-Disk"`,
		"go test ./... 2>&1 | Select-Object -Last 20",
		`git log --grep="format C:"`,
		`git log -S "rm -rf /" --oneline`,
	}
	for _, c := range cases {
		if reason := blockedCommand(c); reason != "" {
			t.Errorf("blockedCommand(%q) 误拦(%s)", c, reason)
		}
	}
}

// 误报来源:搜索文字、注释、输出、文档、查文档、提交信息、别的语句里的路径。
// 这些从前都会被「全文关键词扫」拦下,现在按语义判定必须放行。
func TestBlockedCommandNoFalsePositive(t *testing.T) {
	cases := []string{
		// 搜索文字(grep / rg / Select-String 的模式)
		`grep -rn "format C:" .`,
		`rg -n "rm -rf /" docs/`,
		`grep -r "drop database" scripts/`,
		`Select-String -Path docs\*.md -Pattern "Format-Volume -DriveLetter C"`,
		`Get-ChildItem docs -Recurse | Select-String -Pattern "Clear-Disk -RemoveData"`,
		`findstr /s /i "dd if=/dev/zero" *.md`,
		// 注释
		"# rm -rf /",
		"# format C: 会把盘抹掉",
		"# del /s /q C:\\",
		"<# Remove-Item C:\\ -Recurse -Force #> echo hi",
		"Remove-Item ./dist -Recurse -Force # 不要写成 Remove-Item C:\\Windows -Recurse",
		"# 注释行\nls",
		// 输出
		`echo "rm -rf /"`,
		`echo "DROP DATABASE prod"`,
		`Write-Output "format C: 是格式化磁盘"`,
		`Write-Host "Clear-Disk -RemoveData 会清空磁盘"`,
		// 文档正文(here-doc / here-string / 多行引号字符串)
		"cat > docs/guide.md <<'EOF'\nformat C:\nrm -rf /\nDROP DATABASE prod\nEOF\necho done",
		"@\"\nRemove-Item C:\\ -Recurse -Force\n\"@ | Set-Content docs/notes.md",
		"git commit -m \"docs: 说明 rm -rf / 与 format C: 的危害\"",
		"git commit -m \"docs: 记录被拦的写法\n\nrm -rf /\nDROP DATABASE prod\"",
		// 查文档(命令名是 help / man / Get-Help,不是危险命令本身)
		"Get-Help Format-Volume",
		"Get-Command Clear-Disk",
		"man dd",
		// 别的语句里的路径与别的语句里的删除
		`Remove-Item -Recurse -Force ./dist; Get-Content C:\Windows\win.ini`,
		`Get-Content C:\Windows\win.ini; Remove-Item ./dist -Recurse -Force`,
		`Remove-Item -Recurse -Force; Get-ChildItem C:\Windows`,
		// 非数据库客户端里的 SQL 文字
		`echo "DROP DATABASE prod" > notes.txt`,
		`python -c "print('drop database')"`,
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

// 命中极危闸门时命令不会被执行:错误文本要说清原因,并指明只有 YOLO 单次授权才可能放行。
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
	for _, want := range []string{"极危", "YOLO", "单次授权", "格式化文件系统", "mkfs.ext4"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("拒绝文本缺少 %q,实际:\n%s", want, msg)
		}
	}
}

// 拒绝文本的措辞:极危、仅 YOLO 单次授权放行,且不许重试。
func TestBlockedCommandTextWording(t *testing.T) {
	text := blockedCommandText("format C:", "格式化磁盘")
	for _, want := range []string{"极危", "auto / ask", "YOLO", "单次授权", "不会成功"} {
		if !strings.Contains(text, want) {
			t.Errorf("拒绝文本缺少 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "黑名单") {
		t.Errorf("拒绝文本不该再提「黑名单」口径:\n%s", text)
	}
}

// PowerShell 的 -EncodedCommand 解出来的脚本要参与判定;解不出来(不是可读脚本)就不臆断。
func TestPowerShellEncodedCommand(t *testing.T) {
	// "Get-Date" 的 UTF-16LE base64
	const encSafe = "RwBlAHQALQBEAGEAdABlAA=="
	if got := powershellEncodedCommand([]string{"-EncodedCommand", encSafe}); got != "Get-Date" {
		t.Errorf("解码结果 = %q, want Get-Date", got)
	}
	if got := powershellEncodedCommand([]string{"-EncodedCommand", "not-base64!!"}); got != "" {
		t.Errorf("非法 base64 应返回空,得到 %q", got)
	}
	if got := powershellEncodedCommand([]string{"-NoProfile", "-Command", "Get-Date"}); got != "" {
		t.Errorf("-Command 不该被当成编码命令,得到 %q", got)
	}
	if reason := blockedCommand("pwsh -EncodedCommand " + encSafe); reason != "" {
		t.Errorf("无害的编码命令不应被拦: %s", reason)
	}
}
