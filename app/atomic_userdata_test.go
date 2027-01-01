package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* 用户数据写点的原子性(第二轮审查 P2-4 的回归用例)。
 *
 * 这几处都是用户数据:用户自写的提示词片段、记忆、内置技能正文、压缩存档原文。
 * 裸 os.WriteFile 是先截断再写,进程被杀/磁盘满会留下半截文件(原内容也一起没了);
 * 统一换成 atomicWriteFile(tmp + fsync + rename)后,除内容正确外还要能看出:
 *   - 目录里不留 .felix-tmp-* 临时文件;
 *   - 提示词片段覆写前把上一版有效内容留成 .bak,坏掉的主文件不覆盖好备份;
 *   - 清空自定义(删文件)时主文件与 .bak 一并删掉(不留含正文的孤儿)。 */

// assertNoTempFiles 断言目录里没有原子写残留的临时文件。
func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败 %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".felix-tmp-") {
			t.Fatalf("目录里残留了临时文件: %s", filepath.Join(dir, e.Name()))
		}
	}
}

// TestPromptOverrideBakKeepsPreviousVersion 覆写前留存上一版 .bak;清空自定义时一并删。
func TestPromptOverrideBakKeepsPreviousVersion(t *testing.T) {
	isolateAppData(t)
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	backup := path + promptOverrideBakSuffix

	writePromptOverrideForTest(t, "base", "第一版正文")
	// 第一次保存没有「上一版」→ 不该凭空造一个 .bak
	if _, err := os.Stat(backup); err == nil {
		t.Fatal("首次保存不该产生 .bak(那时还没有上一版)")
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// 第二次保存 → .bak 必须是第一版,且仍是可解析的有效内容
	writePromptOverrideForTest(t, "base", "第二版正文")
	gotBak, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("覆写后应留下 %s: %v", backup, err)
	}
	if string(gotBak) != string(first) {
		t.Fatalf(".bak 不是上一版:\n%s", gotBak)
	}
	if _, perr := parsePromptDoc(string(gotBak)); perr != nil {
		t.Fatalf(".bak 应能正常解析: %v", perr)
	}
	main, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), "第二版正文") {
		t.Fatalf("主文件不是新版:\n%s", main)
	}
	assertNoTempFiles(t, filepath.Dir(path))

	// 清空整份自定义(空集合 = 删文件)→ 主文件与 .bak 一并删掉
	if err := writePromptOverrideDocs(map[string]string{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, backup} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("清空自定义后 %s 应被删除", p)
		}
	}
}

// TestPromptOverrideBadFileDoesNotClobberBak 主文件已损坏时不拿它去覆盖好备份。
func TestPromptOverrideBadFileDoesNotClobberBak(t *testing.T) {
	isolateAppData(t)
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	backup := path + promptOverrideBakSuffix

	writePromptOverrideForTest(t, "base", "好的第一版")
	writePromptOverrideForTest(t, "base", "好的第二版")
	wantBak, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("应已留下 .bak: %v", err)
	}

	// 手工把主文件写坏(半截模板)
	if err := os.WriteFile(path, []byte("# [base]\n未闭合的 {{ 模板"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 再保存一次:坏主文件不能被当成「上一版」去覆盖好备份
	if err := writePromptOverrideDocs(map[string]string{"base": "第三版正文"}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	gotBak, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBak) != string(wantBak) {
		t.Fatalf(".bak 被坏文件覆盖了:\n%s", gotBak)
	}
	main, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), "第三版正文") {
		t.Fatalf("主文件应已是新版:\n%s", main)
	}
}

// TestMemoryWritesAreAtomic 记忆文件写盘走原子写,预算/拒绝语义不变。
func TestMemoryWritesAreAtomic(t *testing.T) {
	ws := t.TempDir()
	memPath := filepath.Join(ws, memoryFile)

	out, err := appendMemoryFile(ws, memoryFile, "- 第一条事实")
	if err != nil {
		t.Fatalf("appendMemoryFile: %v", err)
	}
	got, err := os.ReadFile(memPath)
	if err != nil || string(got) != out {
		t.Fatalf("MEMORY.md 内容与返回值不一致: %q err=%v", got, err)
	}
	assertNoTempFiles(t, ws)

	if _, err := replaceMemoryLine(ws, memoryFile, "第一条", "- 第一条事实(已改写)"); err != nil {
		t.Fatalf("replaceMemoryLine: %v", err)
	}
	removed, remaining, err := removeMemoryLines(ws, memoryFile, "已改写")
	if err != nil || removed != 1 || strings.Contains(remaining, "已改写") {
		t.Fatalf("removeMemoryLines: removed=%d remaining=%q err=%v", removed, remaining, err)
	}
	if err := rewriteMemoryFile(ws, memoryFile, "- 只剩这一条\n"); err != nil {
		t.Fatalf("rewriteMemoryFile: %v", err)
	}
	assertNoTempFiles(t, ws)

	// 体积上限的拒绝语义不变:超限拒绝写入,且原内容不动
	before, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appendMemoryFile(ws, memoryFile, strings.Repeat("x", memoryBudgetProject)); err == nil {
		t.Fatal("超过 8KB 上限应拒绝写入")
	}
	after, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("拒绝写入时原内容被改动了")
	}
	assertNoTempFiles(t, ws)
}

// TestBuiltinSkillWriteAtomic 内置技能落地走原子写(半截 SKILL.md 会被当成用户正文读走)。
func TestBuiltinSkillWriteAtomic(t *testing.T) {
	root := t.TempDir()
	ensureBuiltinSkillsIn(root)
	for name := range builtinSkills {
		dir := filepath.Join(root, filepath.FromSlash(name))
		if _, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil {
			t.Fatalf("内置技能 %s 未落地: %v", name, err)
		}
		assertNoTempFiles(t, dir)
	}
	// 再跑一次(已是最新 → 跳过)同样不留临时文件
	ensureBuiltinSkillsIn(root)
	for name := range builtinSkills {
		assertNoTempFiles(t, filepath.Join(root, filepath.FromSlash(name)))
	}
}

// TestCompactArchiveWritesAtomic 压缩存档(段正文 + manifest)走原子写。
func TestCompactArchiveWritesAtomic(t *testing.T) {
	root := t.TempDir()
	msgs := []map[string]any{
		userMsg("内容甲"), assistantMsg("回复甲"),
		userMsg("内容乙"), assistantMsg("回复乙"),
		userMsg("内容丙"), assistantMsg("回复丙"),
	}
	segs, _ := buildCompactSegments(msgs)
	if len(segs) == 0 {
		t.Fatal("应至少切出一个段")
	}
	dir, err := writeCompactArchive(root, segs)
	if err != nil {
		t.Fatalf("writeCompactArchive: %v", err)
	}
	assertNoTempFiles(t, dir)
	// 段正文内容完整落盘(权限常量仍由 atomicWriteFile 按原样 0600 传入;
	// Windows 上 os.Chmod 只切只读位,Stat 报 0666,所以这里不比对权限位)
	body, err := os.ReadFile(filepath.Join(dir, segs[0].ID+".md"))
	if err != nil {
		t.Fatalf("段文件未落盘: %v", err)
	}
	if string(body) != segs[0].body {
		t.Fatalf("段文件内容与段正文不一致:\n%s", body)
	}
	data, err := os.ReadFile(filepath.Join(dir, "segments.json"))
	if err != nil {
		t.Fatalf("manifest 未落盘: %v", err)
	}
	var m struct {
		Segments []compactSegmentInfo `json:"segments"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest 解析失败: %v", err)
	}
	if len(m.Segments) != 1 || m.Segments[0].ID != segs[0].ID {
		t.Fatalf("manifest 段 = %+v", m.Segments)
	}
}
