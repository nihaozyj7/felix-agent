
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

// 验证 apiKey 与 embeddingKey 双明文配置迁移:一次加载后磁盘两个密钥都应为密文
// (回归:两条迁移路径各自写盘曾把第一个密钥覆盖回明文)
func TestSettingsDualKeyMigration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI 仅 Windows")
	}
	appData := t.TempDir()
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", appData)
	defer os.Setenv("APPDATA", old)

	a := &App{}
	dir, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	plain := `{"apiServer":"https://api.deepseek.com/v1","apiKey":"sk-chat-1","embeddingKey":"sk-embed-2","embeddingModel":"bge-m3"}`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(plain), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := a.loadSettings()
	if cfg.APIKey != "sk-chat-1" || cfg.EmbeddingKey != "sk-embed-2" {
		t.Fatalf("加载应返回明文: apiKey=%q embeddingKey=%q", cfg.APIKey, cfg.EmbeddingKey)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, settingsFile))
	s := string(raw)
	if !strings.Contains(s, `"apiKey": "enc:v1:`) || !strings.Contains(s, `"embeddingKey": "enc:v1:`) {
		t.Fatalf("迁移后两个密钥都应加密落盘,got %s", s)
	}
	// 再次加载:两个密钥都解密回明文
	cfg2 := a.loadSettings()
	if cfg2.APIKey != "sk-chat-1" || cfg2.EmbeddingKey != "sk-embed-2" {
		t.Fatalf("再次加载应解密回明文: apiKey=%q embeddingKey=%q", cfg2.APIKey, cfg2.EmbeddingKey)
	}
}
