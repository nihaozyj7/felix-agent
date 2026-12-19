package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 同名 skill 优先级:工作区 > 用户目录 > 默认目录(覆盖,非删除)
func TestSkillPriorityOverride(t *testing.T) {
	// 隔离 APPDATA
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	defDir := defaultSkillDir()
	userDir := filepath.Join(t.TempDir(), "my-skills")
	ws := filepath.Join(t.TempDir(), "workspace")
	write := func(root, skill, content string) {
		p := filepath.Join(root, skill, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("---\nname: "+skill+"\ndescription: "+content+"\n---\nbody "+content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(defDir, "same", "default-version")
	write(userDir, "same", "user-version")
	write(userDir, "only-user", "u")
	write(filepath.Join(ws, "skills"), "same", "workspace-version")
	write(filepath.Join(ws, "skills"), "only-ws", "w")

	cfg := Settings{SkillDirs: []string{userDir}}
	skills := scanSkills(cfg, ws)
	got := map[string]Skill{}
	for _, s := range skills {
		got[s.Name] = s
	}
	// 同名:工作区覆盖用户、默认
	if s := got["same"]; s.Source != "workspace" || s.Dir != "same" || s.Description != "workspace-version" {
		t.Fatalf("same 应由工作区覆盖, got %+v", s)
	}
	if s := got["only-user"]; s.Source != "user" {
		t.Fatalf("only-user 应为 user, got %+v", s)
	}
	if s := got["only-ws"]; s.Source != "workspace" {
		t.Fatalf("only-ws 应为 workspace, got %+v", s)
	}
	// 无工作区时:用户覆盖默认
	skills2 := scanSkills(cfg, "")
	got2 := map[string]Skill{}
	for _, s := range skills2 {
		got2[s.Name] = s
	}
	if s := got2["same"]; s.Source != "user" || s.Description != "user-version" {
		t.Fatalf("无工作区时 same 应由用户目录覆盖, got %+v", s)
	}
}

// 技能开关只控制「是否给模型用」,不是隐藏:停用的技能在设置界面(ListSkills)仍要列出,
// 只是不进 system prompt 索引、use_skill 也加载不了;重新启用后恢复。
func TestDisabledSkillStillListedButNotInjected(t *testing.T) {
	isolateAppData(t)
	p := filepath.Join(defaultSkillDir(), "offx", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\nname: offx\ndescription: 停用测试\n---\n正文 offx"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t)
	writeAppConfig(t, a, "http://127.0.0.1:1", func(s *Settings) { s.DisabledSkills = []string{"offx"} })

	if skills := a.ListSkills(); len(skills) != 1 || skills[0].Name != "offx" {
		t.Fatalf("停用的技能仍应出现在技能列表, got %+v", skills)
	}
	if idx := skillIndexText(a.loadSettings(), ""); strings.Contains(idx, "offx") {
		t.Fatalf("停用的技能不应进 system prompt 索引: %s", idx)
	}
	if _, err := a.LoadSkill(context.Background(), "offx", ""); err == nil {
		t.Fatalf("停用的技能不应能被 use_skill 加载")
	}

	writeAppConfig(t, a, "http://127.0.0.1:1", nil) // 重新启用
	if idx := skillIndexText(a.loadSettings(), ""); !strings.Contains(idx, "offx") {
		t.Fatalf("重新启用后技能应回到索引: %s", idx)
	}
	if body, err := a.LoadSkill(context.Background(), "offx", ""); err != nil || !strings.Contains(body, "正文 offx") {
		t.Fatalf("重新启用后应可加载, got %q err=%v", body, err)
	}
}

// skill 索引注入 system prompt 超上限时截断,防止前缀无限膨胀
func TestSkillIndexTruncated(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	defDir := defaultSkillDir()
	for i := 0; i < 60; i++ {
		p := filepath.Join(defDir, fmt.Sprintf("skill-%02d", i), "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		content := fmt.Sprintf("---\nname: skill-%02d\ndescription: %s\n---\nbody", i, strings.Repeat("长", 30))
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	idx := skillIndexText(Settings{}, "")
	if idx == "" {
		t.Fatalf("skill 索引不应为空")
	}
	// 允许略超(省略提示行本身);但不能超过上限 + 省略行长度 + 余量
	overhead := len([]rune("- …(更多技能未列出,可直接 use_skill 尝试名称)\n")) + 100
	if len([]rune(idx)) > maxSkillIndexRunes+overhead {
		t.Errorf("索引长度 %d 超过上限 %d", len([]rune(idx)), maxSkillIndexRunes)
	}
	if !strings.Contains(idx, "更多技能未列出") {
		t.Errorf("截断后应含省略提示")
	}
}
