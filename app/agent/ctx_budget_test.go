package agent

import "testing"

/* 上下文预算口径测试
 *
 * 背景:压缩阈值按「当前实际输入占完整窗口」判定(loop.go 的 thresholdTokens),
 * 而兜底线用 msgBudget(窗口 - 固定开销 - 输出预留 - 余量,再按 bias 折算)。
 * 兜底线一旦远小于阈值线,就会抢在用户设定的阈值之前压缩——历史 bug 的成因
 * 正是「输出预留取了模型输出上限 128k」,把 380k 窗口的兜底线压到 31%。
 */

func TestResolveOutputReserve(t *testing.T) {
	cases := []struct {
		name  string
		input int
		want  int
	}{
		{"未配置", 0, 0},
		{"负值视为未配置", -1, 0},
		{"小于上限原样保留", 4096, 4096},
		{"恰等于上限", DefaultOutputReserveTokens, DefaultOutputReserveTokens},
		{"超上限按上限封顶", 128000, DefaultOutputReserveTokens},
	}
	for _, c := range cases {
		if got := resolveOutputReserve(c.input); got != c.want {
			t.Errorf("%s: resolveOutputReserve(%d) = %d, want %d", c.name, c.input, got, c.want)
		}
	}
}

func TestComputeMsgBudget(t *testing.T) {
	const (
		ctxLimit  = 380000
		fixed     = 8511
		maxOutput = 128000
	)
	reserved := resolveOutputReserve(maxOutput)
	// 兜底线必须明显高于「阈值前就触发」的历史错误区间(窗口 31%)。
	if got, want := computeMsgBudget(ctxLimit, fixed, reserved, 1), ctxLimit*80/100; got < want {
		t.Fatalf("未校准时兜底预算 = %d,应 ≥ %d(窗口 80%%),否则会抢在压缩阈值之前触发", got, want)
	}
	// 同一参数下若仍按模型输出上限 128k 预留,兜底线只到窗口 54%——回归标记。
	if legacy := computeMsgBudget(ctxLimit, fixed, maxOutput, 1); legacy >= ctxLimit*80/100 {
		t.Fatalf("回归保护失效:旧口径(预留 128k)算出 %d,本应明显偏小", legacy)
	}
	// bias > 1 表示估算偏低,预算按比例缩小(估算口径与真实占用对齐)。
	calibrated := computeMsgBudget(ctxLimit, fixed, reserved, 1.75)
	if calibrated >= computeMsgBudget(ctxLimit, fixed, reserved, 1) {
		t.Fatalf("bias 校准未生效:%d 应小于未校准值", calibrated)
	}
	// 固定开销过大时保底留 20% 窗口给对话。
	if got, want := computeMsgBudget(ctxLimit, ctxLimit, reserved, 1), ctxLimit/5; got != want {
		t.Fatalf("保底预算 = %d, want %d", got, want)
	}
}

func TestResolveEstThreshold(t *testing.T) {
	const threshold = 266000 // 380k 窗口的 70%
	if got := resolveEstThreshold(threshold, 1); got != threshold {
		t.Errorf("未校准时应保持真实阈值线,得到 %d", got)
	}
	// 估算偏低(bias>1)时折算成估算口径,阈值线同比下调。
	if got, want := resolveEstThreshold(threshold, 1.75), int(float64(threshold)/1.75); got != want {
		t.Errorf("bias=1.75 时阈值线 = %d, want %d", got, want)
	}
	// 估算偏高时不放大阈值线,避免无谓提前压缩。
	if got := resolveEstThreshold(threshold, 0.9); got != threshold {
		t.Errorf("bias<1 时应保持原值,得到 %d", got)
	}
}

// TestThresholdTriggersBeforeBudgetFloor 验证「阈值触发」始终早于「兜底触发」:
// 否则用户设定的 70% 会被 msgBudget 兜底线架空(历史 bug:380k 窗口在 31% 就压缩)。
func TestThresholdTriggersBeforeBudgetFloor(t *testing.T) {
	const (
		ctxLimit  = 380000
		fixed     = 8511
		maxOutput = 128000
		pct       = 70.0
	)
	reserved := resolveOutputReserve(maxOutput)
	threshold := int(float64(ctxLimit) * pct / 100)
	for _, bias := range []float64{1, 1.3, 1.75, 2.0, 3.0} {
		th := resolveEstThreshold(threshold, bias) - fixed // 消息维度阈值线(估算口径)
		budget := computeMsgBudget(ctxLimit, fixed, reserved, bias)
		if th >= budget {
			t.Errorf("bias=%.2f: 阈值线 %d 不低于兜底线 %d,兜底会抢跑", bias, th, budget)
		}
	}
}

// TestCompactReason 验证压缩触发原因可区分:阈值触发与兜底触发分开记录,
// 否则日志里都写 "threshold",无法判断兜底线是否抢在阈值之前生效。
func TestCompactReason(t *testing.T) {
	cases := []struct {
		name          string
		overThreshold bool
		overBudget    bool
		want          string
	}{
		{"阈值触发", true, false, "threshold"},
		{"兜底触发", false, true, "budget"},
		{"两者同时满足记阈值", true, true, "threshold"},
		{"都未满足", false, false, ""},
	}
	for _, c := range cases {
		if got := compactReason(c.overThreshold, c.overBudget); got != c.want {
			t.Errorf("%s: compactReason(%v,%v) = %q, want %q", c.name, c.overThreshold, c.overBudget, got, c.want)
		}
	}
}
