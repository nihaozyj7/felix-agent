package main

import (
	"os"
	"path/filepath"
	"testing"
)

/* 数据目录改名后首次启动要把旧目录 %AppData%\bee 迁移到 %AppData%\Felix,
 * 否则用户已有的设置与对话全部"消失"。 */
func TestAppDirMigratesLegacy(t *testing.T) {
	base := t.TempDir()
	t.Setenv("APPDATA", base)

	oldDir := filepath.Join(base, legacyAppDirName)
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, settingsFile), []byte(`{"theme":"light"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	dir, err := appDir()
	if err != nil {
		t.Fatalf("appDir: %v", err)
	}
	if want := filepath.Join(base, appDirName); dir != want {
		t.Fatalf("数据目录 = %q,期望 %q", dir, want)
	}
	data, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil || string(data) != `{"theme":"light"}` {
		t.Fatalf("迁移后设置内容丢失: %q err=%v", data, err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("旧目录应已被移走,stat err=%v", err)
	}
}

/* 新目录已存在时不得被旧目录覆盖(幂等,且不吞掉用户在新目录里的数据)。 */
func TestAppDirDoesNotOverwriteExisting(t *testing.T) {
	base := t.TempDir()
	t.Setenv("APPDATA", base)

	newDir := filepath.Join(base, appDirName)
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "keep.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Join(base, legacyAppDirName)
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := appDir(); err != nil {
		t.Fatalf("appDir: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(newDir, "keep.txt")); err != nil || string(data) != "new" {
		t.Fatalf("新目录内容被破坏: %q err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(oldDir, "old.txt")); err != nil {
		t.Fatalf("新目录已存在时旧目录应原样保留: %v", err)
	}
}

// 全新安装:两个目录都不存在,应直接创建新目录且不报错
func TestAppDirFreshInstall(t *testing.T) {
	base := t.TempDir()
	t.Setenv("APPDATA", base)

	dir, err := appDir()
	if err != nil {
		t.Fatalf("appDir: %v", err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("新目录未创建: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, legacyAppDirName)); !os.IsNotExist(err) {
		t.Fatalf("不应创建旧目录,stat err=%v", err)
	}
}

// settingsDir 与 appDataDir 必须指向同一个目录(设置、工作区、对话快照共享根目录)
func TestSettingsDirMatchesAppDataDir(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	b, err := appDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("settingsDir=%q appDataDir=%q 不一致", a, b)
	}
}
