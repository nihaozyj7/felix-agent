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

// 验证内置 explore 技能首次落地:frontmatter、探索协议与信息压缩纪律齐全
func TestEnsureBuiltinExploreSkill(t *testing.T) {
	root := t.TempDir()
	ensureBuiltinSkillsIn(root)

	path := filepath.Join(root, "explore", "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("内置 explore skill 未创建: %v", err)
	}
	content := string(data)
	checks := []struct {
		name string
		want string
	}{
		{"frontmatter 名称", "name: explore"},
		{"use_skill 触发词", "use_skill"},
		{"先定位后精读", "grep / glob 定位"},
		{"read 区间精读", "start_line/end_line"},
		{"禁止整读文件", "不要整读文件"},
		{"信息压缩纪律", "只写结论"},
		{"结论需带行号引用", "文件:行号"},
		{"不复述代码", "不复述代码原文"},
		{"不列举读过的文件", "不列举读过的文件"},
	}
	for _, c := range checks {
		if !strings.Contains(content, c.want) {
			t.Errorf("%s:正文缺少 %q", c.name, c.want)
		}
	}
	// 正文长度回归护栏:promptlab 实测「技能正文的成本 = 正文长度 × 轮数」,
	// 正文每多 1000 字,一次 3 轮探索就多烧约 3000 token,而少读几 KB 只省几百 token。
	// 因此正文必须保持极简(见 docs/promptlab/README.md 的实测数据)。
	if n := len([]rune(content)); n > 400 {
		t.Errorf("explore 正文过长(%d 字,上限 400):技能正文成本按「字数 × 轮数」累积,应只保留最高价值的纪律", n)
	}
	// raw string 内不得出现反引号(否则 Go 源码编译失败),此处顺带守住正文风格
	if strings.Contains(content, "```") {
		t.Errorf("explore 正文不应包含 markdown 代码围栏(反引号在 Go raw string 中非法)")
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
