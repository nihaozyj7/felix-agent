package agent

import (
	"strings"
	"testing"
)

/* ================= 硬性截断判定 ================= */

func TestHardTruncationReason(t *testing.T) {
	cases := []struct {
		name string
		resp Resp
		want string // 空串表示未检出硬截断
	}{
		{"正常收尾", Resp{StreamDone: true, FinishReason: "stop", Content: "完成。"}, ""},
		{"工具调用收尾", Resp{StreamDone: true, FinishReason: "tool_calls"}, ""},
		{"长度截断", Resp{StreamDone: true, FinishReason: "length"}, "回复因长度限制被截断"},
		{"连接提前断开", Resp{StreamDone: false, FinishReason: "", Content: "现在读取代码:"}, "流式连接提前断开,回复未正常收尾"},
		{"有 finish_reason 但没发 [DONE](兼容实现,正常收尾)", Resp{StreamDone: false, FinishReason: "stop", Content: "你好。"}, ""},
		{"长度截断且未收到结束标记", Resp{StreamDone: false, FinishReason: "length"}, "回复因长度限制被截断"},
	}
	for _, c := range cases {
		if got := hardTruncationReason(&c.resp); got != c.want {
			t.Fatalf("%s: hardTruncationReason = %q, want %q", c.name, got, c.want)
		}
	}
	if got := hardTruncationReason(nil); got != "" {
		t.Fatalf("nil 响应不应判定为截断,得到 %q", got)
	}
}

/* ================= 异常结束判定(两级) ================= */

// 硬性截断必须无条件续跑:即使用户关掉了「自动续跑」,也不该把半截回复当正常结束
// (2026-11 实测:56 秒后被上游截断的引子被原样 emit 成 done,前端无任何提示)。
func TestAbnormalEndReasonHardTruncationIgnoresSwitch(t *testing.T) {
	judgeCalls := 0
	judge := func() (bool, string) { judgeCalls++; return false, "" }

	resp := Resp{StreamDone: false, Content: "现在重写设置面板:单列分类布局、纯浅色主题"}
	if got := abnormalEndReason(&resp, false, judge); got == "" {
		t.Fatal("硬性截断在 autoContinue=false 时也必须判定为中断")
	}
	if judgeCalls != 0 {
		t.Fatalf("硬性截断已足够定性,不应再调用语义判定,实际调用 %d 次", judgeCalls)
	}
}

// 语义判定受开关与正文长度约束。
func TestAbnormalEndReasonJudgeGating(t *testing.T) {
	long := strings.Repeat("这是一段足够长的正文。", 5)

	cases := []struct {
		name         string
		resp         Resp
		autoContinue bool
		ok           bool
		wantEmpty    bool
		wantCalls    int
	}{
		{"开关关闭不做语义判定", Resp{StreamDone: true, FinishReason: "stop", Content: long}, false, true, true, 0},
		{"正文过短不做语义判定", Resp{StreamDone: true, FinishReason: "stop", Content: "好的。"}, true, true, true, 0},
		{"判定为中断", Resp{StreamDone: true, FinishReason: "stop", Content: long}, true, true, false, 1},
		{"判定为正常结束", Resp{StreamDone: true, FinishReason: "stop", Content: long}, true, false, true, 1},
	}
	for _, c := range cases {
		calls := 0
		judge := func() (bool, string) { calls++; return c.ok, "理由" }
		got := abnormalEndReason(&c.resp, c.autoContinue, judge)
		if c.wantEmpty && got != "" {
			t.Fatalf("%s: 应判为正常结束,得到 %q", c.name, got)
		}
		if !c.wantEmpty && got == "" {
			t.Fatalf("%s: 应判为中断", c.name)
		}
		if calls != c.wantCalls {
			t.Fatalf("%s: 语义判定调用 %d 次,期望 %d 次", c.name, calls, c.wantCalls)
		}
	}
}

// judge 返回空理由时给一个兜底文案(事件提示不能出现空括号)。
func TestAbnormalEndReasonFallbackText(t *testing.T) {
	long := strings.Repeat("这是一段足够长的正文。", 5)
	resp := Resp{StreamDone: true, FinishReason: "stop", Content: long}
	if got := abnormalEndReason(&resp, true, func() (bool, string) { return true, "  " }); got == "" {
		t.Fatal("应返回兜底理由")
	}
}

/* ================= 续跑种子 ================= */

// 只有思考没有正文的轮次也要能续跑,否则用户只会看到「(模型未返回内容)」。
func TestHasContinueSeed(t *testing.T) {
	cases := []struct {
		name string
		resp Resp
		want bool
	}{
		{"有正文", Resp{Content: "正文"}, true},
		{"只有思考", Resp{Reasoning: "思考到一半"}, true},
		{"两者皆空", Resp{}, false},
		{"只有空白", Resp{Content: "  \n", Reasoning: "\t"}, false},
	}
	for _, c := range cases {
		if got := hasContinueSeed(&c.resp); got != c.want {
			t.Fatalf("%s: hasContinueSeed = %v, want %v", c.name, got, c.want)
		}
	}
}
