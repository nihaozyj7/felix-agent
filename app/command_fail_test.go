package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// 失败且无输出时必须回填诊断(退出码/执行目录/常见原因),否则模型只能盲试重跑。
func TestRunCommandFailureDiagNoOutput(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	// 静默非零退出:cmd 批处理与 sh 都支持 `exit 3`
	args, _ := json.Marshal(map[string]any{"command": "exit 3", "timeout": 10})
	_, err := runCommand(ctx, args)
	if err == nil {
		t.Fatal("exit 3 应失败")
	}
	msg := err.Error()
	for _, want := range []string{"退出码 3", "常见原因", "不要原样重试", "执行目录", "命令: exit 3"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("诊断缺少 %q,实际:\n%s", want, msg)
		}
	}
}

// 有输出的失败:正文要带上输出,且不误报「没有任何输出」。
func TestRunCommandFailureDiagWithOutput(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	command := "echo boom; exit 1"
	if runtime.GOOS == "windows" {
		command = "echo boom & exit 1"
	}
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 10})
	_, err := runCommand(ctx, args)
	if err == nil {
		t.Fatal("期望失败")
	}
	msg := err.Error()
	if !strings.Contains(msg, "boom") {
		t.Fatalf("应带命令输出,实际:\n%s", msg)
	}
	if strings.Contains(msg, "没有任何输出") {
		t.Fatalf("有输出时不应报无输出,实际:\n%s", msg)
	}
}
