package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 子技能:父技能目录下的子目录,扫描后带 Parent,索引里缩进挂在父技能下面。
func TestScanSkillsNested(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	root := defaultSkillDir()
	writeSkill := func(rel, name, desc string) {
		p := filepath.Join(root, filepath.FromSlash(rel), "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + desc + "\n---\n正文 " + name
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill("coding", "coding", "通用编程纪律")
	writeSkill("coding/new-project", "new-project", "新项目架构决策")
	writeSkill("coding/existing-project", "existing-project", "现有项目探索")
	writeSkill("standalone", "standalone", "一级技能")

	skills := scanSkills(Settings{}, "")
	if len(skills) != 4 {
		t.Fatalf("应扫描到 4 个技能(1 个一级 + 子技能 + 另一个一级),实际 %d: %+v", len(skills), skills)
	}
	got := map[string]Skill{}
	for _, s := range skills {
		got[s.Name] = s
	}
	if s := got["coding"]; s.Parent != "" || s.Dir != "coding" {
		t.Fatalf("coding 应是一级技能, got %+v", s)
	}
	if s := got["new-project"]; s.Parent != "coding" || s.Dir != "coding/new-project" {
		t.Fatalf("new-project 应是 coding 的子技能, got %+v", s)
	}
	// 排序:父技能在前,子技能紧随其后,其它按名称
	wantOrder := []string{"coding", "existing-project", "new-project", "standalone"}
	for i, name := range wantOrder {
		if skills[i].Name != name {
			t.Fatalf("第 %d 项应为 %q,实际 %q(全部 %+v)", i, name, skills[i].Name, skills)
		}
	}
	idx := skillIndexText(Settings{}, "")
	if !strings.Contains(idx, "\n  - new-project(coding 的子技能)") {
		t.Errorf("索引应把子技能缩进挂在父技能下:\n%s", idx)
	}
}

// 只有子技能、自己没 SKILL.md 的容器目录不登记成技能,但里面的子技能照常可用。
func TestScanSkillsContainerDir(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	root := defaultSkillDir()
	p := filepath.Join(root, "kits", "alpha", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\nname: alpha\ndescription: a\n---\n正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	skills := scanSkills(Settings{}, "")
	if len(skills) != 1 || skills[0].Name != "alpha" || skills[0].Parent != "kits" {
		t.Fatalf("容器目录不应登记为技能,子技能应登记: %+v", skills)
	}
}

// use_skill 允许带父技能前缀(或目录路径)加载子技能,不必记住索引里的精确名字。
func TestLoadSkillNestedName(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	p := filepath.Join(defaultSkillDir(), "coding", "new-project", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\nname: new-project\ndescription: d\n---\n先定架构"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	for _, name := range []string{"new-project", "coding/new-project"} {
		body, err := a.LoadSkill(context.TODO(), name, "")
		if err != nil || !strings.Contains(body, "先定架构") {
			t.Fatalf("LoadSkill(%q) = %q err=%v", name, body, err)
		}
	}
}
