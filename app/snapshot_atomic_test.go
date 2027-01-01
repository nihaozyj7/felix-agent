package main

/* ================= R27:快照与设置的原子写 / 串行化 / 备份回读 =================
 *
 * 旧实现:对话快照与 settings.json 都是「截断 + 写」的整文件覆写,SaveConversation
 * 不持 lockConvWrite,解析失败又被静默当空。写盘瞬间被杀/磁盘满/两个调用交错就会
 * 留下半截 JSON:对话打开为空(再保存一次旧历史就没了)、设置表现为「全丢了」。
 * 这里锁住修复后的行为:原子替换、同一把按对话写锁、坏文件回读 .bak 而不是当空。
 */

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/ctxlog"
)

// TestSettingsFallsBackToBackup settings.json 损坏时回读 .bak,而不是返回默认设置。
func TestSettingsFallsBackToBackup(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	dir := mustSettingsDir(t)

	bak := `{"apiServer":"https://bak.example/v1","apiKey":"sk-bak","models":["m-bak"],"defaultModel":"m-bak"}`
	if err := os.WriteFile(filepath.Join(dir, settingsBackupFile), []byte(bak), 0o644); err != nil {
		t.Fatal(err)
	}
	// settings.json 被写坏(截断的 JSON)
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(`{"apiServer":"https://broken`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := a.loadSettings()
	if cfg.APIServer != "https://bak.example/v1" {
		t.Fatalf("apiServer = %q, 期望回读 .bak", cfg.APIServer)
	}
	if cfg.APIKey != "sk-bak" {
		t.Fatalf("apiKey = %q, 期望回读 .bak", cfg.APIKey)
	}
	if !slices.Contains(cfg.Models, "m-bak") || cfg.DefaultModel != "m-bak" {
		t.Fatalf("模型未从 .bak 回读: models=%v default=%q", cfg.Models, cfg.DefaultModel)
	}
}

// TestCorruptSettingsLogged 损坏回读不是静默过程:必须落一条 ctxlog 事件。
func TestCorruptSettingsLogged(t *testing.T) {
	isolateAppData(t)
	logDir := t.TempDir()
	ctxlog.SetDir(logDir)
	defer ctxlog.SetDir("")

	a := &App{}
	dir := mustSettingsDir(t)
	if err := os.WriteFile(filepath.Join(dir, settingsBackupFile), []byte(`{"apiServer":"https://bak.example/v1","models":["m"],"defaultModel":"m"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(`{"apiServer":`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = a.loadSettings()
	ctxlog.Flush(2 * time.Second)

	kinds := readLogKinds(t, logDir)
	if !slices.Contains(kinds, "settings_corrupt") || !slices.Contains(kinds, "settings_recovered") {
		t.Fatalf("未记录损坏/回读事件,实际记录类型 = %v", kinds)
	}
}

// TestSaveConfigKeepsGoodBackupWhenCurrentCorrupt 当前 settings.json 已损坏时,
// 保存新设置不得用坏内容覆盖已有的 .bak(那是唯一的恢复来源)。
func TestSaveConfigKeepsGoodBackupWhenCurrentCorrupt(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	dir := mustSettingsDir(t)

	goodBak := `{"apiServer":"https://good.example/v1","models":["m1"],"defaultModel":"m1"}`
	if err := os.WriteFile(filepath.Join(dir, settingsBackupFile), []byte(goodBak), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(`{"apiServer":`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := defaultSettings()
	cfg.APIServer = "https://new.example/v1"
	cfg.Models = []string{"m2"}
	cfg.DefaultModel = "m2"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	bak, err := os.ReadFile(filepath.Join(dir, settingsBackupFile))
	if err != nil {
		t.Fatalf("读备份失败: %v", err)
	}
	if string(bak) != goodBak {
		t.Fatalf(".bak 被坏 settings.json 覆盖:\n%s", bak)
	}
	if got := a.loadSettings(); got.APIServer != "https://new.example/v1" {
		t.Fatalf("新设置未生效: %q", got.APIServer)
	}
}

// TestLoadConversationCorruptFallsBackToBak 截断的快照不再静默当空:回读 .bak。
// 关键:.bak 必须由生产写盘路径(writeConvSnapshot)自己产生 —— 手工造一个 .bak
// 会把「生产路径从不写备份」的缺陷盖成绿的。
func TestLoadConversationCorruptFallsBackToBak(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-snap-corrupt"
	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	if r := a.SaveConversation(conv, "备份标题", "", "", json.RawMessage(`[{"role":"user","content":"hi"}]`)); !r.Ok {
		t.Fatalf("首次保存失败: %+v", r)
	}
	// 第二次保存:主文件换成新版,上一版应被留成 .bak
	if r := a.SaveConversation(conv, "新标题", "", "", json.RawMessage(`[{"role":"assistant","content":"v2"}]`)); !r.Ok {
		t.Fatalf("二次保存失败: %+v", r)
	}
	if got := a.LoadConversation(conv); got.Title != "新标题" {
		t.Fatalf("主快照未更新: title = %q", got.Title)
	}
	if _, err := os.Stat(snapPath + ".bak"); err != nil {
		t.Fatalf("生产写盘路径没有留下 .bak: %v", err)
	}
	// 主快照半截(模拟磁盘/杀软损坏)
	if err := os.WriteFile(snapPath, []byte(`{"convId":"conv-snap-corrupt","messages":[{"role":"us`), 0o644); err != nil {
		t.Fatal(err)
	}

	got := a.LoadConversation(conv)
	if got.Title != "备份标题" {
		t.Fatalf("损坏快照应回读 .bak, title = %q", got.Title)
	}
	if len(got.Messages) == 0 || !json.Valid(got.Messages) {
		t.Fatalf("回读的消息不合法: %s", got.Messages)
	}
}

// TestSaveConversationKeepsGoodBackupWhenSnapshotCorrupt 主快照已损坏时再保存,
// 不得用坏内容覆盖已有的好 .bak(那是唯一的恢复来源)。
func TestSaveConversationKeepsGoodBackupWhenSnapshotCorrupt(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-snap-keep-bak"
	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	if r := a.SaveConversation(conv, "好版本", "", "", json.RawMessage(`[{"role":"user","content":"keep"}]`)); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	if r := a.SaveConversation(conv, "新版本", "", "", json.RawMessage(`[{"role":"user","content":"v2"}]`)); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	good, err := os.ReadFile(snapPath + ".bak")
	if err != nil {
		t.Fatalf("没有 .bak: %v", err)
	}
	// 主文件损坏后再保存一次
	if err := os.WriteFile(snapPath, []byte(`{"convId":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.SaveConversation(conv, "又新版本", "", "", json.RawMessage(`[{"role":"user","content":"v3"}]`)); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	bak, err := os.ReadFile(snapPath + ".bak")
	if err != nil {
		t.Fatalf("读 .bak 失败: %v", err)
	}
	if string(bak) != string(good) {
		t.Fatalf("好 .bak 被损坏的主文件覆盖:\n%s", bak)
	}
}

// TestDeleteWorkspaceDataRemovesSnapshotBackup 删除对话时 .bak 必须一并清掉
// (里面是整份对话正文,留着就是孤儿 + 隐私残留)。
func TestDeleteWorkspaceDataRemovesSnapshotBackup(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-del-bak"
	if r := a.SaveConversation(conv, "t1", "", "", json.RawMessage(`[{"role":"user","content":"a"}]`)); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	if r := a.SaveConversation(conv, "t2", "", "", json.RawMessage(`[{"role":"user","content":"b"}]`)); !r.Ok {
		t.Fatalf("保存失败: %+v", r)
	}
	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapPath + ".bak"); err != nil {
		t.Fatalf("准备阶段没有 .bak: %v", err)
	}
	deleteWorkspaceNow(conv)
	if _, err := os.Stat(snapPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("删除对话后 .bak 仍在: %v", err)
	}
	if _, err := os.Stat(snapPath); !os.IsNotExist(err) {
		t.Fatalf("删除对话后快照仍在: %v", err)
	}
}

// TestSaveConversationRejectsNullOverwrite nil/null 快照不得覆盖已有历史;
// 显式空数组 [] 是合法的「清空对话」,照常写入。
func TestSaveConversationRejectsNullOverwrite(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-null-guard"
	msgs := json.RawMessage(`[{"role":"user","content":"history"}]`)
	if r := a.SaveConversation(conv, "标题", "", "", msgs); !r.Ok {
		t.Fatalf("首次保存失败: %+v", r)
	}
	if r := a.SaveConversation(conv, "标题", "", "", nil); r.Ok {
		t.Fatal("空快照应被拒绝")
	}
	if got := a.LoadConversation(conv); !strings.Contains(string(got.Messages), "history") {
		t.Fatalf("已有历史被空快照覆盖: %s", got.Messages)
	}

	if r := a.SaveConversation(conv, "标题", "", "", json.RawMessage(`[]`)); !r.Ok {
		t.Fatalf("显式清空应允许: %+v", r)
	}
	if got := a.LoadConversation(conv); strings.TrimSpace(string(got.Messages)) != "[]" {
		t.Fatalf("清空未生效: %s", got.Messages)
	}
}

// TestCommitWorkspaceRejectsNullSnapshotButStillCommits 空快照不落盘,但代码改动照常提交。
func TestCommitWorkspaceRejectsNullSnapshotButStillCommits(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-commit-null"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if r := a.SaveConversation(conv, "标题", "", "", json.RawMessage(`[{"role":"user","content":"keep"}]`)); !r.Ok {
		t.Fatalf("准备快照失败: %+v", r)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := a.CommitWorkspace(conv, "标题", "", nil)
	if !res.Ok && !res.Committed {
		t.Fatalf("空快照不应阻断版本提交: %+v", res)
	}
	if got := a.LoadConversation(conv); !strings.Contains(string(got.Messages), "keep") {
		t.Fatalf("空快照覆盖了已有历史: %s", got.Messages)
	}
}

// TestSparseSettingsKeepDefaults 稀疏 settings.json(旧配置升级)必须保留默认值:
// 缺失字段的零值会让 CompressThreshold 变 0,
// 而并非所有字段都有 normalize 兜底 → 旧配置升级后静默改变行为。
// 主文件与 .bak 回读两条路径都必须保持旧 loadSettings「先拷 defaults 再 unmarshal」的语义。
func TestSparseSettingsKeepDefaults(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	dir := mustSettingsDir(t)

	// 只含显式字段的稀疏配置(模拟旧版本写下的 settings.json)
	sparse := `{"apiServer":"https://sparse.example/v1","models":["m"],"defaultModel":"m"}`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(sparse), 0o644); err != nil {
		t.Fatal(err)
	}
	assertDefaultsKept := func(t *testing.T, cfg Settings, tag string) {
		t.Helper()
		if cfg.APIServer != "https://sparse.example/v1" || cfg.DefaultModel != "m" {
			t.Fatalf("%s: 显式字段丢失: apiServer=%q defaultModel=%q", tag, cfg.APIServer, cfg.DefaultModel)
		}
		if cfg.CompressThreshold != 70 {
			t.Fatalf("%s: compressThreshold = %v, 期望默认 70", tag, cfg.CompressThreshold)
		}
		if cfg.NotifyVolume != 100 || cfg.Language != "中文" || cfg.DefaultThinking != "medium" || cfg.SendShortcut != "enter" {
			t.Fatalf("%s: 其它默认值丢失: volume=%d lang=%q thinking=%q shortcut=%q",
				tag, cfg.NotifyVolume, cfg.Language, cfg.DefaultThinking, cfg.SendShortcut)
		}
	}
	assertDefaultsKept(t, a.loadSettings(), "主文件")

	// 主文件损坏 → 回读 .bak;稀疏的 .bak 同样不能把缺失字段变成零值
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(`{"apiServer":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, settingsBackupFile), []byte(sparse), 0o644); err != nil {
		t.Fatal(err)
	}
	assertDefaultsKept(t, a.loadSettings(), ".bak")
}

// TestSaveConversationConcurrentAtomic 并发保存同一对话:锁 + 原子写保证落盘文件
// 永远是一份完整 JSON(旧实现两个句柄 truncate/write 交错会写出半截文件)。
func TestSaveConversationConcurrentAtomic(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-save-race"
	big := strings.Repeat("x", 256<<10) // 放大写窗口,让交错更容易出现

	const n = 6
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			msgs := json.RawMessage(`[{"role":"user","content":"` + fmt.Sprintf("%d-", i) + big + `"}]`)
			if r := a.SaveConversation(conv, fmt.Sprintf("标题%d", i), "", "", msgs); !r.Ok {
				t.Errorf("并发保存失败: %+v", r)
			}
		}(i)
	}
	wg.Wait()

	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("读快照失败: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("并发写后快照不是合法 JSON(%d 字节,半截文件)", len(raw))
	}
	got := a.LoadConversation(conv)
	if len(got.Messages) == 0 || !json.Valid(got.Messages) {
		t.Fatalf("并发写后快照不可解析: %s", got.Messages)
	}
}
