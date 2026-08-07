
package main

import (
	"os"
	"strings"
	"path/filepath"
	"runtime"
	"testing"
)

// 验证 DPAPI 迁移闭环:明文 settings.json → loadSettings 返回明文且文件变密文
// → 再次 loadSettings 解密返回明文(模拟 9:23/9:30 构建就地替换 bug 后用户环境)
func TestSettingsKeyMigrationLoop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI 仅 Windows")
	}
	// 隔离配置目录
	appData := t.TempDir()
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", appData)
	defer os.Setenv("APPDATA", old)

	a := &App{}
	dir, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	// 明文配置
	plain := `{"apiServer":"https://api.deepseek.com/v1","apiKey":"sk-plain-123","defaultModel":"deepseek-chat"}`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(plain), 0o644); err != nil {
		t.Fatal(err)
	}
	// 第一次加载:应返回明文,且磁盘已是密文
	cfg1 := a.loadSettings()
	if cfg1.APIKey != "sk-plain-123" {
		t.Fatalf("第一次加载应返回明文,got %q", cfg1.APIKey)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, settingsFile))
	if !strings.Contains(string(raw), "enc:v1:") {
		t.Fatalf("迁移后磁盘应为密文,got %s", raw)
	}
	// 第二次加载(模拟发消息时 StartStream 再读):应解密回明文
	cfg2 := a.loadSettings()
	if cfg2.APIKey != "sk-plain-123" {
		t.Fatalf("第二次加载应解密回明文,got %q", cfg2.APIKey)
	}
}
