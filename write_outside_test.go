package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"felix/agent"
)

// makeDirLink 创建目录链接:优先 os.Symlink,Windows 无特权时回退 mklink /J
// (junction 不需要管理员权限),让逃逸场景在本机测试里真实生效而不是被跳过。
func makeDirLink(t *testing.T, link, target string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Logf("创建 junction 失败:%v %s", err, strings.TrimSpace(string(out)))
		return false
	}
	return true
}

// TestOutsideWriteSymlinkEscape 校验「词法在工作区内、实际经 symlink 指向工作区外」的
// 写入目标:引擎会判为越界(弹确认条),secureWriteTarget 仍拒绝,错误文案里引导用户
// 去点确认条(与判定一致,不会出现确认条永不出现的死角)。
func TestOutsideWriteSymlinkEscape(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(ws, "link")
	if !makeDirLink(t, link, outside) {
		t.Skipf("当前环境无法创建目录链接")
	}
	target := filepath.Join(link, "deep", "evil.txt")

	mk := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": path})
		return b
	}

	// 1) 引擎侧:判为越界,值即目标绝对路径(前端据此弹确认条)
	if got := outsideWriteTarget("write", mk(target), ws); got != target {
		t.Fatalf("symlink 穿透应判越界,got %q, want %q", got, target)
	}
	// 2) 工作区内普通路径:不判越界
	if got := outsideWriteTarget("write", mk(filepath.Join(ws, "ok.txt")), ws); got != "" {
		t.Fatalf("工作区内普通路径不应判越界,got %q", got)
	}
	// 3) 校验侧与判定侧一致:同样拒绝(未授权)
	base := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	_, err := resolveWritePath(base, target)
	if err == nil {
		t.Fatalf("symlink 穿透写入应被拒绝")
	}
	if !strings.Contains(err.Error(), "确认条") {
		t.Errorf("越界错误文案应引导用户在确认条中允许,实际 %q", err.Error())
	}
	// 4) 用户允许后放行(与本轮其余越界写行为一致)
	approved := context.WithValue(base, agent.OutsideWriteKey, true)
	if _, err := resolveWritePath(approved, target); err != nil {
		t.Fatalf("已授权时应放行,got err %v", err)
	}
}

// TestOutsideWriteSymlinkTargetNotEscape 校验目标本身是工作区内的符号链接时不算越界
// (由 secureWriteTarget 直接拒绝,错误文案不应再引导用户去点确认条)。
func TestOutsideWriteSymlinkTargetNotEscape(t *testing.T) {
	ws := t.TempDir()
	file := filepath.Join(ws, "real.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("准备文件失败:%v", err)
	}
	link := filepath.Join(ws, "alias.txt")
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("当前环境无法创建符号链接:%v", err)
	}
	if got := outsideWriteTarget("write", json.RawMessage(`{"path":"`+escJSONPath(link)+`"}`), ws); got != "" {
		t.Fatalf("目标本身是工作区内符号链接不应判越界,got %q", got)
	}
	base := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	_, err := resolveWritePath(base, link)
	if err == nil {
		t.Fatalf("目标为符号链接应被拒绝")
	}
	if strings.Contains(err.Error(), "确认条") {
		t.Errorf("非越界错误不应引导用户去点确认条,实际 %q", err.Error())
	}
}

// escJSONPath 把 Windows 路径转成可安全拼进 JSON 字符串字面量的形式。
func escJSONPath(p string) string {
	b, _ := json.Marshal(p)
	s := string(b)
	return strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
}
