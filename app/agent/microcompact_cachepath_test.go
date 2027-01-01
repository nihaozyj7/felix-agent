package agent

import (
	"strings"
	"testing"
)

// 占位文本必须带上「[结果已保存] 路径」:模型据此 read 一次取回原文,
// 而不是按参数重跑工具(重读同一文件是历史上下文浪费的大头)。
func TestMicroCompactKeepsCachePath(t *testing.T) {
	// 样本用 previewResult 的真实格式:路径后带「 (共 N 字符)」,占位里不能把这个后缀当路径。
	long := "[结果已保存] C:\\Users\\x\\AppData\\Roaming\\Felix\\toolcache\\id-1\\run_command-ab12.txt (共 9000 字符)\n" +
		"共 300 条匹配:\n" + strings.Repeat("some matched line\n", 60)
	ph := oldResultPlaceholder("grep {\"pattern\":\"x\"}", long)
	if !strings.Contains(ph, "toolcache") || !strings.Contains(ph, "ab12.txt") {
		t.Fatalf("占位应保留落盘路径,实际:%q", ph)
	}
	const wantPath = `C:\Users\x\AppData\Roaming\Felix\toolcache\id-1\run_command-ab12.txt`
	if !strings.HasSuffix(ph, "取回(不必重跑工具):"+wantPath) {
		t.Fatalf("取回路径应为纯路径(不带「 (共 N 字符)」后缀,模型照带后缀的串 read 会失败),实际:%q", ph)
	}
	if !strings.Contains(ph, "read 该路径") {
		t.Fatalf("占位应提示用 read 取回,实际:%q", ph)
	}
	if len([]rune(ph)) > microCompactMaxPlaceholderRunes {
		t.Fatalf("占位超长:%d", len([]rune(ph)))
	}
}

// 没有落盘路径时退回「按参数重新调用」的提示(行为与改造前一致)。
func TestMicroCompactWithoutCachePath(t *testing.T) {
	long := "共 300 条匹配:\n" + strings.Repeat("some matched line\n", 60)
	ph := oldResultPlaceholder("grep {\"pattern\":\"x\"}", long)
	if !strings.Contains(ph, "重新调用该工具") {
		t.Fatalf("无落盘路径时应提示重新调用,实际:%q", ph)
	}
}
