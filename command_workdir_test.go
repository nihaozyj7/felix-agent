package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// resolveWorkdir 的解析规则:空=工作区、相对=相对工作区、绝对=原样、非法当场报错。
func TestResolveWorkdir(t *testing.T) {
	ws := t.TempDir()
	sub := filepath.Join(ws, "frontend")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		workdir string
		want    string
		wantErr string
	}{
		{name: "空等于工作区", workdir: "", want: ws},
		{name: "相对路径", workdir: "frontend", want: sub},
		{name: "带引号", workdir: `"frontend"`, want: sub},
		{name: "绝对路径", workdir: sub, want: sub},
		{name: "不存在", workdir: "nope", wantErr: "不存在"},
		{name: "指向文件", workdir: "a.txt", wantErr: "不是目录"},
	}
	for _, c := range cases {
		got, err := resolveWorkdir(ws, c.workdir)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("%s: 期望错误含 %q,实际 %v", c.name, c.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: 意外错误 %v", c.name, err)
		}
		if got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// 端到端:workdir 指定子目录后,命令确实在该目录执行(不再需要 cd 子目录 && ...)
func TestRunCommandWorkdir(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	command := "pwd"
	if runtime.GOOS == "windows" {
		// pwsh 里裸 `cd` 是 Set-Location,无参数会回到用户主目录;取当前路径用 Get-Location
		command = "(Get-Location).Path"
	}
	args, _ := json.Marshal(map[string]any{"command": command, "workdir": "frontend", "timeout": 10})
	out, err := runCommand(ctx, args)
	if err != nil {
		t.Fatalf("runCommand error: %v", err)
	}
	if !strings.Contains(out, "frontend") {
		t.Fatalf("期望输出含 frontend(当前目录),实际 %q", out)
	}
}

// 端到端:workdir 不存在时直接报错并提示路径,不进入命令执行
func TestRunCommandBadWorkdir(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	args, _ := json.Marshal(map[string]any{"command": "cd", "workdir": "no-such-dir"})
	_, err := runCommand(ctx, args)
	if err == nil || !strings.Contains(err.Error(), "workdir 不存在") {
		t.Fatalf("期望 workdir 不存在错误,实际 %v", err)
	}
}
