package compact

import (
	"context"
	"strings"
	"testing"
)

// 压缩子 agent 的工具与内置工具同一口径:未知参数必须报错,不能静默忽略。
func TestCompactToolsRejectUnknownArgs(t *testing.T) {
	sb, err := NewSandbox(t.TempDir(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range NewTools(sb, NewCoverage()) {
		_, err := tool.Handler(context.Background(), []byte(`{"no_such_param":1}`))
		if err == nil || !strings.Contains(err.Error(), "未知字段") || !strings.Contains(err.Error(), "no_such_param") {
			t.Errorf("%s 应拒绝未知参数并点名该字段,得到 %v", tool.Name, err)
		}
	}
}
