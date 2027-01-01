package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestBuiltinContextLimit 内置窗口表命中规则:小写包含匹配、顺序即优先级。
func TestBuiltinContextLimit(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"deepseek-flash", 1_048_576},
		{"deepseek-v4-pro", 1_048_576},
		{"gpt-5-mini", 400_000},
		{"gpt-6-astra", 1_050_000}, // 先命中更具体的 gpt-6
		{"anthropic/claude-sonnet-5", 1_000_000},
		{"Claude-Opus-5", 1_000_000}, // 大小写不敏感
		{"gemini-3.8-flash", 1_048_576},
		{"qwen3.7-plus", 1_048_576},
		{"glm-5.1", 200_000},
		{"glm-5.2", 1_048_576},
		{"doubao-seed-2-1-turbo", 262_144},
		{"doubao-seed-2-1", 1_048_576},
		{"grok-4", 500_000},
		{"some-unknown-model", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := BuiltinContextLimit(c.model); got != c.want {
			t.Errorf("BuiltinContextLimit(%q) = %d, want %d", c.model, got, c.want)
		}
	}
}

// TestResolveContextLimitFallback 未收录模型回退默认窗口。
func TestResolveContextLimitFallback(t *testing.T) {
	if got := ResolveContextLimit("some-unknown-model"); got != DefaultContextTokens {
		t.Errorf("未收录模型 = %d, want %d", got, DefaultContextTokens)
	}
	if got := ResolveContextLimit("gpt-5"); got != 400_000 {
		t.Errorf("已收录模型 = %d, want 400000", got)
	}
}

// TestContextTableMatchesFrontend 内置窗口表必须与前端 MODEL_CONTEXT_TABLE 逐条一致
// (前端负责展示与请求参数,Go 侧负责运行中切模型后重算预算;两套真相漂移会导致
// 「界面显示 1M、实际按 128K 压缩」)。直接读前端源码校验,改表漏同步即失败。
func TestContextTableMatchesFrontend(t *testing.T) {
	path := filepath.Join("..", "frontend", "src", "utils", "context.ts")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取前端窗口表失败(%s): %v", path, err)
	}
	src := string(data)
	const marker = "MODEL_CONTEXT_TABLE: Record<string, number> = {"
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatalf("前端源码找不到 %q", marker)
	}
	block := src[i+len(marker):]
	if j := strings.Index(block, "};"); j >= 0 {
		block = block[:j]
	} else {
		t.Fatal("前端窗口表未找到结尾 };")
	}

	// 只取 'key': value 形式的表项(注释行不匹配)
	entryRE := regexp.MustCompile(`'([^']+)':\s*([0-9_]+)`)
	matches := entryRE.FindAllStringSubmatch(block, -1)
	if len(matches) == 0 {
		t.Fatal("前端窗口表解析为空")
	}
	if len(matches) != len(modelContextTable) {
		t.Fatalf("窗口表条数不一致: 前端 %d 条, Go %d 条", len(matches), len(modelContextTable))
	}
	for k, m := range matches {
		limit, err := strconv.Atoi(strings.ReplaceAll(m[2], "_", ""))
		if err != nil {
			t.Fatalf("解析前端第 %d 条 limit 失败: %v", k, err)
		}
		if m[1] != modelContextTable[k].Key || limit != modelContextTable[k].Limit {
			t.Errorf("第 %d 条不一致: 前端 {%q:%d}, Go {%q:%d}",
				k, m[1], limit, modelContextTable[k].Key, modelContextTable[k].Limit)
		}
	}

	// 默认兜底窗口也须一致
	defRE := regexp.MustCompile(`DEFAULT_CONTEXT_TOKENS\s*=\s*([0-9_]+)`)
	dm := defRE.FindStringSubmatch(src)
	if dm == nil {
		t.Fatal("前端源码找不到 DEFAULT_CONTEXT_TOKENS")
	}
	def, err := strconv.Atoi(strings.ReplaceAll(dm[1], "_", ""))
	if err != nil {
		t.Fatalf("解析 DEFAULT_CONTEXT_TOKENS 失败: %v", err)
	}
	if def != DefaultContextTokens {
		t.Errorf("默认窗口不一致: 前端 %d, Go %d", def, DefaultContextTokens)
	}
}
