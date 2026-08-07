
package main

import (
	"os"
	"path/filepath"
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
