package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* UI 状态存储(前端 localStorage 的后端替代)测试:
 * 覆盖读写/覆盖/删除、特殊字符 key、大小写冲突、损坏文件容错。 */

func uiStateTestApp(t *testing.T) *App {
	t.Helper()
	// 隔离 APPDATA:uiStateDir 走 appDataDir → %APPDATA%\Felix\uistate
	t.Setenv("APPDATA", t.TempDir())
	return &App{}
}

func TestUIStateSaveLoad(t *testing.T) {
	a := uiStateTestApp(t)

	cases := map[string]string{
		"wrc-chat-index-v1": `{"conversations":[{"id":"c1","title":"中文标题"}],"activeId":"c1"}`,
		"wrc-theme":         "light",
		"wrc-empty":         "", // 空串也要能存回来(与「键不存在」区分)
	}
	for k, v := range cases {
		if err := a.UIStateSave(k, v); err != "" {
			t.Fatalf("保存 %q 失败: %s", k, err)
		}
	}

	snap := a.UIStateLoad()
	if snap.Error != "" {
		t.Fatalf("读取失败: %s", snap.Error)
	}
	if len(snap.Values) != len(cases) {
		t.Fatalf("条目数 = %d, 期望 %d(%v)", len(snap.Values), len(cases), snap.Values)
	}
	for k, want := range cases {
		if got, ok := snap.Values[k]; !ok || got != want {
			t.Fatalf("键 %q = %q(存在=%v), 期望 %q", k, got, ok, want)
		}
	}

	// 覆盖写:同一 key 再存一次,值应替换且不产生新文件
	if err := a.UIStateSave("wrc-theme", "dark"); err != "" {
		t.Fatalf("覆盖写失败: %s", err)
	}
	snap = a.UIStateLoad()
	if snap.Values["wrc-theme"] != "dark" {
		t.Fatalf("覆盖后 wrc-theme = %q, 期望 dark", snap.Values["wrc-theme"])
	}
	if len(snap.Values) != len(cases) {
		t.Fatalf("覆盖写后条目数 = %d, 期望 %d", len(snap.Values), len(cases))
	}
}

func TestUIStateDelete(t *testing.T) {
	a := uiStateTestApp(t)
	if err := a.UIStateSave("wrc-sidebar-w", "280"); err != "" {
		t.Fatalf("保存失败: %s", err)
	}
	if err := a.UIStateDelete("wrc-sidebar-w"); err != "" {
		t.Fatalf("删除失败: %s", err)
	}
	if _, ok := a.UIStateLoad().Values["wrc-sidebar-w"]; ok {
		t.Fatal("删除后仍能读到该键")
	}
	// 重复删除不算错误
	if err := a.UIStateDelete("wrc-sidebar-w"); err != "" {
		t.Fatalf("重复删除报错: %s", err)
	}
	// 空 key 报错
	if err := a.UIStateSave("", "x"); err == "" {
		t.Fatal("空 key 应报错")
	}
	if err := a.UIStateDelete(""); err == "" {
		t.Fatal("空 key 删除应报错")
	}
}

func TestUIStateFilePathUnique(t *testing.T) {
	dir := "D:\\x"
	cases := []string{
		"wrc-theme",
		"WRC-THEME",             // 仅大小写不同(Windows 文件系统不敏感)→ 必须不同文件
		"a/b:c*?\"<>|",          // 非法文件名字符 → 净化后可落地
		strings.Repeat("长", 40), // 超长 key → 截断 + crc 区分
	}
	seen := map[string]string{}
	for _, k := range cases {
		p := uiStateFilePath(dir, k)
		if prev, ok := seen[p]; ok {
			t.Fatalf("键 %q 与 %q 映射到同一路径 %s", k, prev, p)
		}
		seen[p] = k
		base := filepath.Base(p)
		if strings.ContainsAny(base, `/\:*?"<>|`) {
			t.Fatalf("键 %q 的文件名 %q 含非法字符", k, base)
		}
		if !strings.HasSuffix(base, ".json") {
			t.Fatalf("键 %q 的文件名 %q 未以 .json 结尾", k, base)
		}
	}
}

func TestUIStateLoadToleratesCorruption(t *testing.T) {
	a := uiStateTestApp(t)
	if err := a.UIStateSave("wrc-good", "ok"); err != "" {
		t.Fatalf("保存失败: %s", err)
	}
	dir, err := uiStateDir()
	if err != nil {
		t.Fatalf("uiStateDir: %v", err)
	}
	// 损坏文件 + 缺 key 的文件 + 目录 + 非 json 文件,均应被跳过
	if err := os.WriteFile(filepath.Join(dir, "broken_00000001.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nokey_00000002.json"), []byte(`{"value":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	snap := a.UIStateLoad()
	if snap.Error != "" {
		t.Fatalf("读取报错(应容错): %s", snap.Error)
	}
	if len(snap.Values) != 1 || snap.Values["wrc-good"] != "ok" {
		t.Fatalf("读取结果 = %v, 期望仅 wrc-good=ok", snap.Values)
	}
}

func TestUIStateEmptyDirFirstRun(t *testing.T) {
	a := uiStateTestApp(t)
	snap := a.UIStateLoad()
	if snap.Error != "" {
		t.Fatalf("首次启动读取报错: %s", snap.Error)
	}
	if len(snap.Values) != 0 {
		t.Fatalf("首次启动读到 %d 条, 期望 0", len(snap.Values))
	}
	// 读取不应留下空目录以外的内容;写入后目录应可正常创建
	if err := a.UIStateSave("wrc-x", "1"); err != "" {
		t.Fatalf("首次写入失败: %s", err)
	}
}
