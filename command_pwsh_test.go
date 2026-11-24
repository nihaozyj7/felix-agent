//go:build windows

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

/* ================= PowerShell 7 执行路径回归测试 =================
 *
 * run_command 在本机是 pwsh 语义,以下三条是切 shell 时最容易坏掉的点:
 * 中文输出编码、多行脚本、原生命令的退出码透传。
 */

// runInTempWorkspace 在临时工作区里跑一条命令,返回输出与错误。
func runInTempWorkspace(t *testing.T, command string) (string, error) {
	t.Helper()
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 20})
	return runCommand(ctx, args)
}

// 中文输出必须按 UTF-8 回来(不能是 GBK 乱码,也不能带 BOM)。
func TestRunCommandPowerShellChineseOutput(t *testing.T) {
	out, err := runInTempWorkspace(t, `Write-Output "构建完成 ✓"`)
	if err != nil {
		t.Fatalf("命令执行失败: %v", err)
	}
	if !strings.Contains(out, "构建完成") {
		t.Fatalf("中文输出乱码,实际 %q", out)
	}
}

// 多行脚本原样执行(切 shell 前 cmd 会把内联多行拆坏,所以模型总被要求先落文件)。
func TestRunCommandPowerShellMultiline(t *testing.T) {
	out, err := runInTempWorkspace(t, "$a = 1\n$b = 2\nWrite-Output ($a + $b)")
	if err != nil {
		t.Fatalf("多行脚本执行失败: %v", err)
	}
	if strings.TrimSpace(out) != "3" {
		t.Fatalf("期望输出 3,实际 %q", out)
	}
}

// 原生命令非零退出必须透传成工具错误:pwsh -File 自己不传递退出码,
// 靠脚本尾部的 exit $LASTEXITCODE 兜住(否则 git/go/npm 失败会被当成成功)。
func TestRunCommandPowerShellExitCodePropagation(t *testing.T) {
	_, err := runInTempWorkspace(t, "cmd /c exit 7")
	if err == nil {
		t.Fatal("原生命令非零退出应报错")
	}
	if !strings.Contains(err.Error(), "退出码 7") {
		t.Fatalf("退出码未透传,实际 %v", err)
	}
}
