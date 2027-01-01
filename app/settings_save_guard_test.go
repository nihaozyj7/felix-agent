package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// saveGuardFixture 写入一份「像用户真实配置」的设置(地址/密钥/模型/默认模型齐全)。
func saveGuardFixture(t *testing.T, a *App) {
	t.Helper()
	cfg := defaultSettings()
	cfg.APIServer = "https://api.example.com/v1"
	cfg.APIKey = "sk-live-123"
	cfg.Models = []string{"m1", "m2"}
	cfg.DefaultModel = "m1"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("准备配置失败: %v", err)
	}
}

// TestSaveConfigRejectsBlankShellOverwrite 盘上已有配置时,零值设置不得把整份配置抹掉。
func TestSaveConfigRejectsBlankShellOverwrite(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	saveGuardFixture(t, a)
	dir := mustSettingsDir(t)

	before, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil {
		t.Fatalf("读 settings.json 失败: %v", err)
	}
	// 这正是历史上把用户密钥清掉的那次调用(测试忘了隔离 APPDATA)
	if err := a.SaveConfig(Settings{DisablePerfLog: true}); err == nil {
		t.Fatal("零值设置覆盖已有配置时应返回错误")
	}
	after, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil {
		t.Fatalf("读 settings.json 失败: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("被拒绝的保存不应改动 settings.json")
	}
	got := a.loadSettings()
	if got.APIKey != "sk-live-123" || got.APIServer != "https://api.example.com/v1" || len(got.Models) != 2 {
		t.Fatalf("配置应原样保留,实际: 地址=%q 密钥=%q 模型=%v", got.APIServer, got.APIKey, got.Models)
	}
}

// TestSaveConfigKeepsBackup 覆写前留一份上一版 settings.json(.bak)。
func TestSaveConfigKeepsBackup(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	saveGuardFixture(t, a)
	dir := mustSettingsDir(t)

	first, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil {
		t.Fatalf("读 settings.json 失败: %v", err)
	}
	cfg := a.loadSettings()
	cfg.HistoryLimit = 42
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	bak, err := os.ReadFile(filepath.Join(dir, settingsBackupFile))
	if err != nil {
		t.Fatalf("应留存备份 %s: %v", settingsBackupFile, err)
	}
	if string(bak) != string(first) {
		t.Fatal("备份内容应是覆写前的上一版")
	}
	if got := a.loadSettings().HistoryLimit; got != 42 {
		t.Fatalf("新设置未生效,historyLimit=%d", got)
	}
}

// TestSaveConfigAllowsBlankOnEmpty 全新安装(盘上还没有配置)时,空设置仍可正常保存。
func TestSaveConfigAllowsBlankOnEmpty(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	if err := a.SaveConfig(Settings{}); err != nil {
		t.Fatalf("首次空白保存应允许: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mustSettingsDir(t), settingsFile)); err != nil {
		t.Fatalf("应写出 settings.json: %v", err)
	}
}

// TestSaveConfigKeepsStartMode 启动模式必须真正落盘:Settings 结构体里缺字段时
// JSON 会静默丢弃该键,前端改完「恢复上次的对话」保存一次就变回「打开新对话」。
func TestSaveConfigKeepsStartMode(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	saveGuardFixture(t, a)

	cfg := a.loadSettings()
	cfg.StartMode = "last"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(mustSettingsDir(t), settingsFile))
	if err != nil {
		t.Fatalf("读 settings.json 失败: %v", err)
	}
	if !strings.Contains(string(raw), `"startMode": "last"`) {
		t.Fatalf("settings.json 未写出 startMode:\n%s", raw)
	}
	if got := a.loadSettings().StartMode; got != "last" {
		t.Fatalf("启动模式未持久化,回读为 %q", got)
	}
	// 非法值(含零值)一律回退 new
	cfg.StartMode = "whatever"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if got := a.loadSettings().StartMode; got != "new" {
		t.Fatalf("非法启动模式应回退 new,实际 %q", got)
	}
}

// TestSaveConfigAllowsClearingKey 守卫不误伤「用户清空密钥但保留模型」的正常保存。
func TestSaveConfigAllowsClearingKey(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	saveGuardFixture(t, a)

	cfg := a.loadSettings()
	cfg.APIKey = ""
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("清空密钥应允许: %v", err)
	}
	if got := a.loadSettings().APIKey; got != "" {
		t.Fatalf("密钥应已清空,实际: %q", got)
	}
}
