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
	if !strings.Contains(content, "优先用 edit") {
		t.Errorf("正文缺少工作流关键工具 edit")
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

// 验证 explore 技能已退役:其纪律改为常驻 system prompt,不再落地技能文件。
//
// 依据 docs/promptlab/README.md 实测:纪律常驻后仍保留技能时,prompt tokens +2.5%、
// 首动作合规率从 100% 掉到 50%(一半会话把首个动作花在 use_skill 上)。
func TestExploreSkillRetired(t *testing.T) {
	root := t.TempDir()
	ensureBuiltinSkillsIn(root)

	if _, err := os.Stat(filepath.Join(root, "explore", "SKILL.md")); err == nil {
		t.Fatal("explore 技能应已退役,不应再落地到技能目录")
	}
	if _, ok := builtinSkills["explore"]; ok {
		t.Fatal("builtinSkills 不应再包含 explore")
	}
	if _, ok := retiredBuiltinSkills["explore"]; !ok {
		t.Fatal("retiredBuiltinSkills 应记录 explore 的历史正文以便清理")
	}
	// 探索纪律必须仍在(改为常驻),且同样受「正文极简」约束
	if n := len([]rune(exploreDisciplineText)); n > 400 {
		t.Errorf("常驻探索纪律过长(%d 字 > 400):正文成本按「字数 × 轮数」累积", n)
	}
	if strings.Contains(exploreDisciplineText, "```") {
		t.Error("探索纪律不应包含 markdown 代码围栏")
	}
}

// 退役清理:未编辑过的旧技能文件被删除;用户编辑过的保留。
func TestRetireBuiltinSkill(t *testing.T) {
	root := t.TempDir()
	legacy := retiredBuiltinSkills["explore"]

	// 1) 内容与历史内置版本一致 → 删除
	dir := filepath.Join(root, "explore")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureBuiltinSkillsIn(root)
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("未编辑过的旧 explore 技能应被清理")
	}

	// 2) 用户编辑过 → 保留原样
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	custom := "---\nname: explore\ndescription: 我自己的技能\n---\n自定义正文\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureBuiltinSkillsIn(root)
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("用户编辑过的技能不应被删除: %v", err)
	}
	if string(data) != custom {
		t.Errorf("用户编辑过的技能被改动:got %q want %q", string(data), custom)
	}

	// 3) 幂等:再跑一次不出错、不误删
	ensureBuiltinSkillsIn(root)
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Fatalf("重复执行应保持用户技能: %v", err)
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
