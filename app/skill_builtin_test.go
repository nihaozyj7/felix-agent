package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 验证内置技能首次落地:空目录下创建各技能的 SKILL.md
// 独立一级技能,不再有 coding 父技能/子技能/ANALYSIS.md,也不再把 plan.md 约定写进技能。
func TestEnsureBuiltinSkillsCreates(t *testing.T) {
	root := t.TempDir()
	ensureBuiltinSkillsIn(root)

	for _, tc := range []struct {
		dir   string
		front string
		keys  []string
	}{
		{"felix-help", "name: felix-help", []string{"MCP 服务器", "SKILL.md", "工具审批"}},
		{"new-project", "name: new-project", []string{"决策顺序", "骨架", "plan 工具"}},
		{"existing-project", "name: existing-project", []string{"探索顺序", "影响面", "plan 工具"}},
	} {
		path := filepath.Join(root, tc.dir, "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("内置技能 %s 未创建: %v", tc.dir, err)
		}
		content := string(data)
		if !strings.Contains(content, tc.front) {
			t.Errorf("%s 缺少 frontmatter %q", tc.dir, tc.front)
		}
		if !strings.Contains(content, "use_skill") {
			t.Errorf("%s 的 description 缺少 use_skill 触发词", tc.dir)
		}
		for _, key := range tc.keys {
			if !strings.Contains(content, key) {
				t.Errorf("%s 正文缺少 %q", tc.dir, key)
			}
		}
		// 各技能是独立的一级技能,不能再提「coding 子技能」或旧专属文件。
		for _, banned := range []string{"coding 的子技能", "ANALYSIS.md", "plan.md", "{{SKILL_DIR}}"} {
			if strings.Contains(content, banned) {
				t.Errorf("%s 不应再出现 %q", tc.dir, banned)
			}
		}
	}
	// 旧 coding 目录及其附属文件/子技能不应再落地。
	for _, gone := range []string{
		filepath.Join(root, "coding"),
		filepath.Join(root, "coding", "ANALYSIS.md"),
		filepath.Join(root, "coding", "new-project", "SKILL.md"),
	} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("不应再创建旧路径 %s", gone)
		}
	}
	if _, ok := builtinSkills["coding"]; ok {
		t.Error("builtinSkills 不应再包含 coding")
	}
	for _, name := range []string{"new-project", "existing-project", "felix-help"} {
		if _, ok := builtinSkills[name]; !ok {
			t.Errorf("builtinSkills 缺少 %s", name)
		}
	}
	if _, ok := builtinSkills["video"]; ok {
		t.Error("builtinSkills 不应再包含 video(已退役,视频交给第三方技能)")
	}
}

// 验证正文里的 {{SKILL_DIR}} 在加载时展开为该技能目录的绝对路径,
// 模型因此拿到可直接 read 的地址(技能源文件保持路径无关)。
func TestLoadSkillBodyExpandsSkillDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "SKILL.md")
	body := "---\nname: demo\ndescription: d\n---\nread {{SKILL_DIR}}/ANALYSIS.md\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := loadSkillBody(path)
	if strings.Contains(got, "{{SKILL_DIR}}") {
		t.Errorf("占位符未被展开: %q", got)
	}
	want := filepath.ToSlash(dir) + "/ANALYSIS.md"
	if !strings.Contains(got, want) {
		t.Errorf("展开结果应包含 %q,实际 %q", want, got)
	}
	if strings.Contains(got, "name: demo") {
		t.Errorf("frontmatter 应被去掉,实际 %q", got)
	}
}

// 验证 coding 技能已退役:历史摘要表登记齐全,且未编辑过的旧目录连同旧子技能/
// ANALYSIS.md 一起清理;用户编辑过的保留。
func TestCodingSkillRetired(t *testing.T) {
	legacy := retiredBuiltinSkillHashes["coding"]
	if len(legacy) != 9 {
		t.Fatalf("retiredBuiltinSkillHashes 应登记 coding 的全部 9 份历史摘要,实际 %d 份", len(legacy))
	}
	for i, h := range legacy {
		if !isSkillHashHex(h) {
			t.Fatalf("coding 第 %d 份历史摘要不是 64 位小写十六进制: %q", i+1, h)
		}
	}

	// 机制验证:磁盘内容摘要命中历史表 → 整体清理(用合成正文,不依赖已删除的旧文本)
	root := t.TempDir()
	dir := filepath.Join(root, "coding")
	if err := os.MkdirAll(filepath.Join(dir, "new-project"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := "---\nname: coding\n---\n旧正文\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ANALYSIS.md"), []byte("old analysis"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new-project", "SKILL.md"), []byte("old sub"), 0o644); err != nil {
		t.Fatal(err)
	}
	retireBuiltinSkillsFrom(root, map[string][]string{"coding": {skillTextHash(old)}})
	if _, err := os.Stat(dir); err == nil {
		t.Error("未编辑过的旧 coding 技能目录应被整体清理")
	}

	// 用户编辑过(摘要不命中历史表)→ 保留原样
	root = t.TempDir()
	dir = filepath.Join(root, "coding")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	custom := "---\nname: coding\ndescription: 我自己的技能\n---\n自定义正文\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	retireBuiltinSkillsFrom(root, map[string][]string{"coding": {skillTextHash(old)}})
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("用户编辑过的技能不应被删除: %v", err)
	}
	if string(data) != custom {
		t.Errorf("用户编辑过的技能被改动:got %q want %q", string(data), custom)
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
	if _, ok := retiredBuiltinSkillHashes["explore"]; !ok {
		t.Fatal("retiredBuiltinSkillHashes 应记录 explore 的历史摘要以便清理")
	}
}

// 验证 video 技能已退役:用户认为视频能力交给第三方技能更灵活,不再内置。
// 三份曾自动落地的正文摘要都要登记,否则老用户本机那份会残留成幽灵技能。
func TestVideoSkillRetired(t *testing.T) {
	legacy := retiredBuiltinSkillHashes["video"]
	if len(legacy) != 3 {
		t.Fatalf("retiredBuiltinSkillHashes 应登记 video 的全部 3 份历史摘要,实际 %d 份", len(legacy))
	}
	for i, h := range legacy {
		if !isSkillHashHex(h) {
			t.Fatalf("video 第 %d 份历史摘要不是 64 位小写十六进制: %q", i+1, h)
		}
	}

	// 机制验证:未编辑过的旧 video 目录被整体清理
	old := "---\nname: video\ndescription: 旧版\n---\n旧正文\n"
	root := t.TempDir()
	dir := filepath.Join(root, "video")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	retireBuiltinSkillsFrom(root, map[string][]string{"video": {skillTextHash(old)}})
	if _, err := os.Stat(dir); err == nil {
		t.Error("未编辑过的旧 video 技能应被清理")
	}

	// 用户编辑过 → 保留原样
	root = t.TempDir()
	dir = filepath.Join(root, "video")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	custom := "---\nname: video\ndescription: 我自己找的第三方视频技能\n---\n自定义正文\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	retireBuiltinSkillsFrom(root, map[string][]string{"video": {skillTextHash(old)}})
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("用户编辑过的技能不应被删除: %v", err)
	}
	if string(data) != custom {
		t.Errorf("用户编辑过的技能被改动:got %q want %q", string(data), custom)
	}
}

// 退役清理:未编辑过的旧技能文件被删除;用户编辑过的保留;换行差异不误判。
func TestRetireBuiltinSkill(t *testing.T) {
	root := t.TempDir()
	legacy := "---\nname: explore\n---\n旧版正文\n"
	table := map[string][]string{"explore": {skillTextHash(legacy)}}

	// 1) 内容摘要命中历史版本(即使换行是 CRLF、首尾多空白)→ 删除
	dir := filepath.Join(root, "explore")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("\r\n  "+strings.ReplaceAll(legacy, "\n", "\r\n")+"  \r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	retireBuiltinSkillsFrom(root, table)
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
	retireBuiltinSkillsFrom(root, table)
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("用户编辑过的技能不应被删除: %v", err)
	}
	if string(data) != custom {
		t.Errorf("用户编辑过的技能被改动:got %q want %q", string(data), custom)
	}

	// 3) 幂等:再跑一次不出错、不误删
	retireBuiltinSkillsFrom(root, table)
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Fatalf("重复执行应保持用户技能: %v", err)
	}
}

// 历史摘要表本身的自检:全部是规范的 64 位小写十六进制、同一技能内不重复
// (写成大写或少一位会静默永不命中)。同时把当前内置正文的摘要打进日志,
// 以后改正文时直接 `go test -run TestBuiltinSkillLegacyHashes -v` 抄走旧版的摘要追加进表。
func TestBuiltinSkillLegacyHashes(t *testing.T) {
	check := func(table string, m map[string][]string) {
		for name, hashes := range m {
			seen := map[string]bool{}
			for _, h := range hashes {
				if !isSkillHashHex(h) {
					t.Errorf("%s[%s] 有非法摘要 %q", table, name, h)
				}
				if seen[h] {
					t.Errorf("%s[%s] 摘要重复: %s", table, name, h)
				}
				seen[h] = true
			}
		}
	}
	check("builtinSkillLegacyHashes", builtinSkillLegacyHashes)
	check("retiredBuiltinSkillHashes", retiredBuiltinSkillHashes)
	for name, content := range builtinSkills {
		t.Logf("当前内置正文摘要 %s = %s(以此为准;改正文前先把旧版摘要追加进 builtinSkillLegacyHashes)", name, skillTextHash(content))
	}
}

// 验证内置技能不覆盖用户已编辑的内容
func TestEnsureBuiltinSkillsNoOverwrite(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"new-project", "existing-project", "felix-help"} {
		path := filepath.Join(root, name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		custom := "name: " + name + "\n用户自定义内容"
		if err := os.WriteFile(path, []byte(custom), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ensureBuiltinSkillsIn(root)
	for _, name := range []string{"new-project", "existing-project", "felix-help"} {
		path := filepath.Join(root, name, "SKILL.md")
		data, _ := os.ReadFile(path)
		want := "name: " + name + "\n用户自定义内容"
		if string(data) != want {
			t.Errorf("%s 内置技能被覆盖:got %q want %q", name, string(data), want)
		}
	}
}
