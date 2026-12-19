package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// system prompt 的结构不变式:常驻 base 在最前(稳定前缀),工作区文件(AGENTS.md /
// MEMORY.md)排在 base 之后;无工作区时不注入工作区内容;同样输入必须产出同样文本。
// 断言只锁这些结构事实,不锁 base 的具体段落或措辞(base 是可编辑文本,用户会改)。
func TestMemoryInjectedAfterBase(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()

	// 无工作区时不应有工作区记忆文本
	if s := workspaceMemory(""); s != "" {
		t.Fatalf("无工作区不应有工作区记忆文本,got %q", s)
	}

	// 空工作区(还没有 MEMORY.md)时 system prompt 就是 base 本身
	base := buildAgentSystem(defaultSettings(), ws)

	// 写入 MEMORY.md:内容必须出现,且 base 原封不动地作为前缀保留
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("- 已有结论\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(out, "已有结论") {
		t.Fatalf("工作区记忆未注入 system prompt: %q", out)
	}
	if !strings.HasPrefix(out, base) {
		t.Fatalf("记忆内容改动了 base 前缀(会击穿前缀缓存):\nbase=%q\nout=%q", base, out)
	}
	if len(out) <= len(base) {
		t.Fatalf("有记忆时 system prompt 应比纯 base 更长: out=%q", out)
	}

	// 幂等:同样输入必须产出完全一致的文本,否则会破坏 system prompt 前缀缓存
	if a, b := buildAgentSystem(defaultSettings(), ws), buildAgentSystem(defaultSettings(), ws); a != b {
		t.Fatal("system prompt 输出不稳定,会破坏前缀缓存")
	}
}
