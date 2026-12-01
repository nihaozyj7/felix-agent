package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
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
	if !strings.Contains(content, "优先 edit") {
		t.Errorf("正文缺少工作流关键工具 edit")
	}
	// 验证命令必须来自项目本身,不能写死成某个语言/某个项目的命令——
	// 技能会用在各种项目里,写死的命令会让模型在别的项目里跑错检查,
	// 甚至把项目里本来就红的存量失败当成本次改动弄红的。
	if !strings.Contains(content, "验证口径") {
		t.Errorf("正文缺少「验证口径」节(说明命令从项目里读)")
	}
	for _, hard := range []string{"go test ./...", "go vet ./...", "npm run build"} {
		if strings.Contains(content, hard) {
			t.Errorf("正文不应写死验证命令 %q,应改为从项目里读", hard)
		}
	}
	// 项目类型相关指引拆到子技能:父技能只做分流,子技能各自承载架构决策 / 探索约定。
	for _, key := range []string{"判定项目类型", "new-project", "existing-project"} {
		if !strings.Contains(content, key) {
			t.Errorf("正文缺少对 %q 的指引", key)
		}
	}
	if strings.Contains(content, "## A. 新项目") {
		t.Error("新项目指引应移入子技能 new-project,不再留在父技能正文")
	}
	for _, sub := range []struct{ dir, front, key string }{
		{"new-project", "name: new-project", "决策顺序"},
		{"existing-project", "name: existing-project", "探索顺序"},
	} {
		p := filepath.Join(root, "coding", sub.dir, "SKILL.md")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("子技能 %s 未落地: %v", sub.dir, err)
		}
		if !strings.Contains(string(data), sub.front) || !strings.Contains(string(data), sub.key) {
			t.Errorf("子技能 %s 内容不完整", sub.dir)
		}
	}
	if !strings.Contains(content, "plan.md") {
		t.Errorf("正文缺少需求清单 plan.md")
	}
	if !strings.Contains(content, "签收") {
		t.Errorf("正文缺少任务签收指导")
	}
	if !strings.Contains(content, "未验证项") {
		t.Errorf("正文缺少 plan.md 头部「未验证项」约定")
	}
	// 防回退:拆分必须是无条件动作,不能重新交给模型自判复杂度。
	if strings.Contains(content, "复杂任务") {
		t.Errorf("正文不应再出现「复杂任务」——那会让模型把拆分降级为可选步骤")
	}
	// 附属文件:ANALYSIS.md 随技能落地,且正文用 {{SKILL_DIR}} 引用它。
	analysisPath := filepath.Join(root, "coding", "ANALYSIS.md")
	analysis, err := os.ReadFile(analysisPath)
	if err != nil {
		t.Fatalf("内置 coding 技能的附属文件 ANALYSIS.md 未创建: %v", err)
	}
	if !strings.Contains(string(analysis), "参考物") {
		t.Errorf("ANALYSIS.md 缺少歧义判定(参考物)指引")
	}
	if !strings.Contains(content, "{{SKILL_DIR}}/ANALYSIS.md") {
		t.Errorf("正文应以 {{SKILL_DIR}} 引用附属文件,才能跨机器解析")
	}
	// 防回退:引用附属文件必须给完整路径。「本目录」这种写法模型无从定位——
	// use_skill 只回传正文,不告诉模型技能目录在哪。
	if strings.Contains(content, "本目录") {
		t.Errorf("正文不应出现「本目录」,须直接写出 {{SKILL_DIR}}/ANALYSIS.md")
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

// 验证内置技能升级:用户未编辑的旧版被覆盖为新版,编辑过的保留。
// 每个历史版本都要能升到当前版——包括拆分前那一版(拆分后还须补齐子技能目录,
// 否则老用户只拿到新的父技能正文、子技能文件却从没落地)。
func TestEnsureBuiltinSkillsUpgradesUnedited(t *testing.T) {
	legacy := builtinSkillLegacy["coding"]
	if len(legacy) == 0 {
		t.Fatal("builtinSkillLegacy 应记录 coding 的历史正文,否则老用户无法升级")
	}
	for i, old := range legacy {
		t.Run(fmt.Sprintf("v%d", i+1), func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "coding", "SKILL.md")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}
			ensureBuiltinSkillsIn(root)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(data)) != strings.TrimSpace(builtinSkills["coding"]) {
				t.Error("未编辑的旧版内置技能应被升级为新版")
			}
			if _, err := os.Stat(filepath.Join(root, "coding", "ANALYSIS.md")); err != nil {
				t.Errorf("升级时应补齐附属文件: %v", err)
			}
			for _, sub := range []string{"new-project", "existing-project"} {
				if _, err := os.Stat(filepath.Join(root, "coding", sub, "SKILL.md")); err != nil {
					t.Errorf("升级时应补齐子技能 %s: %v", sub, err)
				}
			}
		})
	}
}

// 验证附属文件同样受「未编辑才升级」覆盖:老用户本机已有旧版 ANALYSIS.md 时,
// 内置更新必须能到达它(否则正文改了却只对全新安装生效),用户改过的仍原样保留。
func TestEnsureBuiltinSkillsUpgradesExtraFile(t *testing.T) {
	legacy := builtinSkillExtraLegacy["coding"]["ANALYSIS.md"]
	if len(legacy) == 0 {
		t.Fatal("builtinSkillExtraLegacy 应记录 coding/ANALYSIS.md 的旧版正文,否则老用户无法升级")
	}
	edited := "# 我自己的拆分指引\n"
	for _, tc := range []struct {
		name    string
		content string
		wantNew bool
	}{
		{"未编辑的旧版", legacy[0], true},
		{"用户编辑过", edited, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "coding", "ANALYSIS.md")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			ensureBuiltinSkillsIn(root)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.content
			if tc.wantNew {
				want = string(builtinSkillExtras["coding"]["ANALYSIS.md"])
			}
			if strings.TrimSpace(string(data)) != strings.TrimSpace(want) {
				t.Errorf("附属文件内容不符:未编辑的旧版应升级为新版,编辑过的应原样保留")
			}
		})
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
	// 探索纪律必须仍在(改为常驻 base 片段的一部分),且同样受「正文极简」约束
	base := builtinPromptDefault(agent.PromptBase)
	if !strings.Contains(base, "## 探索纪律") {
		t.Fatal("base 片段里应有探索纪律")
	}
	discipline := sectionAfter(base, "## 探索纪律")
	if n := len([]rune(discipline)); n > 400 {
		t.Errorf("常驻探索纪律过长(%d 字 > 400):正文成本按「字数 × 轮数」累积", n)
	}
	if strings.Contains(discipline, "```") {
		t.Error("探索纪律不应包含 markdown 代码围栏")
	}
}

// sectionAfter 取正文里某个二级标题到下一个二级标题之间的内容(找不到返回空串)。
func sectionAfter(text, title string) string {
	idx := strings.Index(text, title)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(title):]
	if next := strings.Index(rest, "\n## "); next >= 0 {
		rest = rest[:next]
	}
	return strings.TrimSpace(rest)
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
