package agent

import "testing"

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
