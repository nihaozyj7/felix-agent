package agent

import (
	"strings"
	"testing"
)

func TestTokenEstimateBiasDefault(t *testing.T) {
	ResetTokenEstimateBias()
	if got := TokenEstimateBias(); got != 1 {
		t.Fatalf("未校准时 bias 应为 1,实际 %v", got)
	}
}

func TestCalibrateTokenEstimate(t *testing.T) {
	cases := []struct {
		name  string
		steps [][2]int // {est, real}
		want  float64
	}{
		{name: "首个样本直接采用", steps: [][2]int{{1000, 1200}}, want: 1.2},
		{name: "无效样本被忽略", steps: [][2]int{{1000, 0}, {0, 500}, {-1, 100}}, want: 1},
		{name: "比值越界被忽略", steps: [][2]int{{1000, 10000}, {1000, 10}}, want: 1},
		{
			name:  "EMA 平滑收敛",
			steps: [][2]int{{1000, 1400}, {1000, 1400}},
			want:  1.4, // 1.4*0.7 + 1.4*0.3 = 1.4
		},
		{
			name:  "反向样本拉回",
			steps: [][2]int{{1000, 1400}, {1000, 1000}},
			want:  1.4*0.7 + 1.0*0.3, // 1.28
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ResetTokenEstimateBias()
			for _, s := range c.steps {
				CalibrateTokenEstimate(s[0], s[1])
			}
			got := TokenEstimateBias()
			if diff := got - c.want; diff > 1e-9 || diff < -1e-9 {
				t.Fatalf("bias = %v, want %v", got, c.want)
			}
		})
	}
}

func TestHasVisionContent(t *testing.T) {
	plain := []map[string]any{{"role": "user", "content": "hi"}}
	if hasVisionContent(plain) {
		t.Fatal("纯文本消息不应判定为带图")
	}
	vision := []map[string]any{{"role": "user", "content": []map[string]any{
		{"type": "text", "text": "看图"},
		{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,xx"}},
	}}}
	if !hasVisionContent(vision) {
		t.Fatal("vision 数组消息应判定为带图")
	}
}

// TestRealInputTokens 校验真实口径的取数规则:
// 有实测值时以 prompt_tokens 为基准、只叠加新增消息的估算;
// 无实测值(首轮)时退回「估算 × 偏置」。
func TestRealInputTokens(t *testing.T) {
	msgs := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 400)},
		{"role": "assistant", "content": strings.Repeat("b", 400)},
	}
	tests := []struct {
		name       string
		lastTokens int
		lastCount  int
		want       int
	}{
		{"首轮无实测值按估算折算", 0, 0, int(float64(EstimateMessagesTokens(msgs)+100) * TokenEstimateBias())},
		{"有实测值叠加新增消息", 5000, 1, 5000 + EstimateMessagesTokens(msgs[1:])},
		{"基准已覆盖全部消息", 5000, 2, 5000},
		{"基准条数越界不加增量", 5000, 9, 5000},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RealInputTokens(tc.lastTokens, tc.lastCount, msgs, 100); got != tc.want {
				t.Fatalf("RealInputTokens(%d,%d) = %d, want %d", tc.lastTokens, tc.lastCount, got, tc.want)
			}
		})
	}
}
