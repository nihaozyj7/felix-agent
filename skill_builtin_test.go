package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 验证内置技能首次落地:空目录下创建 coding/SKILL.md,frontmatter 与工作流正文齐全
func TestEnsureBuiltinSkillsCreates(t *testing.T) {
	root := t.TempDir()
	ensureBuiltinSkillsIn(root)

	path := filepath.Join(root, "coding", "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("内置 coding skill 未创建: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "name: coding") {
		t.Errorf("缺少 frontmatter name: coding")
	}
	if !strings.Contains(content, "use_skill") {
		t.Errorf("description 缺少 use_skill 触发词")
	}
	if !strings.Contains(content, "edit_files") {
		t.Errorf("正文缺少工作流关键工具 edit_files")
	}
	if !strings.Contains(content, "go test ./...") {
		t.Errorf("正文缺少验证示例 go test ./...")
	}
	if !strings.Contains(content, "plan.md") {
		t.Errorf("正文缺少复杂任务计划清单 plan.md")
	}
	if !strings.Contains(content, "签收") {
		t.Errorf("正文缺少任务签收指导")
	}
	if !strings.Contains(content, "remember") {
		t.Errorf("正文缺少写入记忆 remember 指导")
	}
}

// 验证内置技能不覆盖用户已编辑的内容
func TestEnsureBuiltinSkillsNoOverwrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "coding", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	custom := "name: coding\n用户自定义内容"
	if err := os.WriteFile(path, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureBuiltinSkillsIn(root)
	data, _ := os.ReadFile(path)
	if string(data) != custom {
		t.Errorf("内置技能被覆盖:got %q want %q", string(data), custom)
	}
}
