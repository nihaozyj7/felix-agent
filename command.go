package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

/* ================= 命令执行 与 展示附件 ================= */

// attachmentFile 展示类工具的附件信息(挂到 tool_result 事件,前端渲染附件卡片)
type attachmentFile struct {
	Path  string `json:"path"`            // 文件绝对路径
	Name  string `json:"name"`            // 文件名
	Size  int64  `json:"size"`            // 字节数
	Group string `json:"group,omitempty"` // 分组名(可选)
	Intro string `json:"intro,omitempty"` // 介绍(可选)
}

// parseShowFilesResult 解析 show_files 工具的返回 JSON 为附件列表
func parseShowFilesResult(result, ws string) ([]StreamAttachment, error) {
	var files []attachmentFile
	if err := json.Unmarshal([]byte(result), &files); err != nil {
		return nil, err
	}
	out := make([]StreamAttachment, 0, len(files))
	for _, f := range files {
		out = append(out, StreamAttachment{
			Path:  f.Path,
			Name:  f.Name,
			Size:  f.Size,
			Group: f.Group,
			Intro: f.Intro,
		})
	}
	return out, nil
}

const commandTimeout = 120 * time.Second
const commandOutputLimit = 20000

// runCommand 在对话工作区目录下执行命令(Windows 用 cmd /c,其余用 sh -c)。
// 输出截断到 commandOutputLimit;同时返回 stdout+stderr。
func runCommand(ctx context.Context, command string) (string, error) {
	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区,无法执行命令")
	}

	runCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "cmd", "/c", command)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", command)
	}
	cmd.Dir = ws

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()

	out := strings.TrimSpace(buf.String())
	if len(out) > commandOutputLimit {
		// 在 rune 边界截断,避免切断多字节 UTF-8 字符
		runes := []rune(out)
		if len(runes) > commandOutputLimit {
			out = string(runes[:commandOutputLimit]) + "\n…(输出过长,已截断)"
		}
	}
	if out == "" {
		out = "(无输出)"
	}

	msg := fmt.Sprintf("命令: %s\n执行目录: %s\n%s", command, ws, out)
	if err != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("命令执行超时(%ds)", commandTimeout/time.Second)
		}
		if runCtx.Err() == context.Canceled {
			return "", fmt.Errorf("命令执行已取消")
		}
		// 命令本身非零退出:输出有值,作为错误附带返回
		return "", fmt.Errorf("命令执行失败(%v)\n%s", err, msg)
	}
	return msg, nil
}
