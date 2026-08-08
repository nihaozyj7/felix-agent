package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 用户画像 markdown 机制(userprofile.go) ================= */

// 首次 ensure 创建模板;已存在不覆盖
func TestUserProfileFile(t *testing.T) {
	isolateAppData(t)
	p, err := ensureUserProfile()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("画像文件未创建: %v", err)
	}
	data, _ := os.ReadFile(p)
	for _, want := range []string{"# 用户画像", "## 偏好", "## 行事准则", "## 习惯"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("模板缺少 %q:\n%s", want, data)
		}
	}
	// 已存在:ensure 不覆盖用户/AI 写入的内容
	custom := "## 偏好\n- 用户偏好英文\n"
	if err := os.WriteFile(p, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureUserProfile(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != custom {
		t.Errorf("ensure 不应覆盖已存在的画像文件,got:\n%s", got)
	}
}

// 指引段:注入路径与维护说明,不注入内容
func TestUserProfileGuideText(t *testing.T) {
	isolateAppData(t)
	g := userProfileGuideText()
	if g == "" {
		t.Fatal("指引为空")
	}
	if !strings.Contains(g, "## 用户画像") || !strings.Contains(g, "user-profile.md") {
		t.Fatalf("指引应包含标题与文件路径:\n%s", g)
	}
	if !strings.Contains(g, "read_file") || !strings.Contains(g, "write_file") {
		t.Fatalf("指引应说明用 read_file 读取、write_file 更新:\n%s", g)
	}
}

// 写工具白名单:画像文件(全局唯一工作区外路径)可写,其他工作区外路径拒绝
func TestWriteToolUserProfileWhitelist(t *testing.T) {
	isolateAppData(t)
	prof, err := userProfilePath()
	if err != nil {
		t.Fatal(err)
	}

	// 无工作区也能写画像文件
	out, err := callTool(t, "write_file", "", map[string]any{"path": prof, "content": "测试内容"})
	if err != nil {
		t.Fatalf("画像写入失败: %v", err)
	}
	if !strings.Contains(out, "已写入") {
		t.Errorf("返回异常: %s", out)
	}
	data, _ := os.ReadFile(prof)
	if string(data) != "测试内容" {
		t.Errorf("画像文件内容错误: %q", data)
	}

	// replace_in_file 修改画像
	if _, err := callTool(t, "replace_in_file", "", map[string]any{
		"path": prof, "old": "测试内容", "new": "新内容",
	}); err != nil {
		t.Fatalf("replace_in_file 写画像失败: %v", err)
	}
	data, _ = os.ReadFile(prof)
	if string(data) != "新内容" {
		t.Errorf("replace 后内容错误: %q", data)
	}

	// multi_edit 修改画像
	if _, err := callTool(t, "multi_edit", "", map[string]any{
		"path":  prof,
		"edits": []map[string]any{{"old": "新内容", "new": "最终内容"}},
	}); err != nil {
		t.Fatalf("multi_edit 写画像失败: %v", err)
	}

	// delete_range 删除画像中的段落
	if err := os.WriteFile(prof, []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, "delete_range", "", map[string]any{
		"path": prof, "start_anchor": "a", "end_anchor": "b",
	}); err != nil {
		t.Fatalf("delete_range 写画像失败: %v", err)
	}
	data, _ = os.ReadFile(prof)
	if string(data) != "c\n" {
		t.Errorf("delete_range 后内容错误: %q", data)
	}

	// 工作区外的其他绝对路径:仍拒绝
	outside := filepath.Join(t.TempDir(), "x.txt")
	if _, err := callTool(t, "write_file", "", map[string]any{"path": outside, "content": "x"}); err == nil {
		t.Fatal("工作区外绝对路径写入应被拒绝")
	}

	// 无工作区写相对路径:拒绝
	if _, err := callTool(t, "write_file", "", map[string]any{"path": "a.txt", "content": "x"}); err == nil {
		t.Fatal("无工作区写相对路径应拒绝")
	}

	// 有工作区时,普通文件仍受工作区约束(回归)
	ws := t.TempDir()
	if _, err := callTool(t, "write_file", ws, map[string]any{"path": "in.txt", "content": "x"}); err != nil {
		t.Fatalf("工作区内写入应成功: %v", err)
	}
	if _, err := callTool(t, "write_file", ws, map[string]any{"path": "../out.txt", "content": "x"}); err == nil {
		t.Fatal("工作区逃逸写入应被拒绝")
	}
}

// buildAgentSystemWithProfile:注入画像指引段
func TestSystemPromptProfileGuide(t *testing.T) {
	isolateAppData(t)
	def := defaultSettings()
	sys := buildAgentSystemWithProfile(def, "")
	if !strings.Contains(sys, "## 用户画像") || !strings.Contains(sys, "user-profile.md") {
		t.Fatalf("画像指引未注入 system prompt:\n%s", sys)
	}
	if !strings.Contains(sys, "read_file") {
		t.Fatalf("指引应说明 AI 可自行读取:\n%s", sys)
	}
}

// 记忆开关:关闭时不注入画像指引
func TestSystemPromptProfileDisabled(t *testing.T) {
	isolateAppData(t)
	cfg := defaultSettings()
	cfg.UserProfileEnabled = false
	sys := buildAgentSystemWithProfile(cfg, "")
	if strings.Contains(sys, "## 用户画像") || strings.Contains(sys, "user-profile.md") {
		t.Fatalf("记忆关闭时不应注入画像指引:\n%s", sys)
	}
	// 关闭时也不应创建画像文件
	if _, err := os.Stat(mustUserProfilePath(t)); err == nil {
		t.Fatal("记忆关闭时不应创建画像文件")
	}
}

// 默认配置开启用户记忆;旧设置文件(无 userProfileEnabled 字段)加载后仍是默认开启
func TestUserProfileEnabledDefault(t *testing.T) {
	isolateAppData(t)
	if !defaultSettings().UserProfileEnabled {
		t.Fatal("默认应开启用户记忆")
	}
	dir, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	old := `{"apiServer":"https://api.deepseek.com/v1","apiKey":"sk","theme":"dark"}`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	if cfg := a.loadSettings(); !cfg.UserProfileEnabled {
		t.Fatal("设置文件缺少 userProfileEnabled 字段时应保持默认开启")
	}
}

// 启动清理:删除旧版向量记忆库 memories.jsonl
func TestRemoveLegacyMemoryFile(t *testing.T) {
	isolateAppData(t)
	dir, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "memory", "memories.jsonl")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old data"), 0o644); err != nil {
		t.Fatal(err)
	}
	removeLegacyMemoryFile()
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("旧记忆库文件应被删除,err=%v", err)
	}
	// 文件不存在时静默跳过(不报错)
	removeLegacyMemoryFile()
}

// mustUserProfilePath 取画像文件路径(测试用;出错即失败)
func mustUserProfilePath(t *testing.T) string {
	t.Helper()
	p, err := userProfilePath()
	if err != nil {
		t.Fatal(err)
	}
	return p
}
