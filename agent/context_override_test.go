package agent

import "testing"

// TestContextOverridesApply 覆盖合并规则:>0 的项覆盖请求解析值,<= 0 表示
// 用户未单独设置、沿用请求值(历史 bug:判定只用请求开始时的快照,运行中
// 调整「输入上下文」不生效,长工具循环按旧阈值线反复压缩)。
func TestContextOverridesApply(t *testing.T) {
	cases := []struct {
		name         string
		ov           contextOverrides
		wantLimit    int
		wantReserved int
		wantPct      float64
	}{
		{"无覆盖沿用请求值", contextOverrides{}, 128000, 16384, 70},
		{"输入上下文覆盖", contextOverrides{inputLimit: 256000}, 256000, 16384, 70},
		{"输出上限覆盖且封顶", contextOverrides{outputLimit: 52000}, 128000, DefaultOutputReserveTokens, 70},
		{"输出上限小值直通", contextOverrides{outputLimit: 8000}, 128000, 8000, 70},
		{"压缩阈值覆盖", contextOverrides{thresholdPct: 50}, 128000, 16384, 50},
		{"三项全部覆盖", contextOverrides{inputLimit: 256000, outputLimit: 8000, thresholdPct: 80}, 256000, 8000, 80},
		{"负值零值均视为未设置", contextOverrides{inputLimit: -1, outputLimit: 0, thresholdPct: -5}, 128000, 16384, 70},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			limit, reserved, pct := c.ov.apply(128000, 16384, 70)
			if limit != c.wantLimit || reserved != c.wantReserved || pct != c.wantPct {
				t.Fatalf("apply = (%d, %d, %v), 期望 (%d, %d, %v)",
					limit, reserved, pct, c.wantLimit, c.wantReserved, c.wantPct)
			}
		})
	}
}
