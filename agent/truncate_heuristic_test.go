package agent

import "testing"

/* ================= 本地确定性截断规则 ================= */

func TestTruncationHeuristic(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		wantTrunc bool
	}{
		// 实测现场:上游 56 秒后断流,只留下这句引子
		{"以冒号结尾", "现在重写设置面板：单列分类布局、纯浅色主题、ClearType 清晰文字、热键冲突检测、托盘行为与取色键配置：", true},
		{"英文冒号结尾", "Here is the plan:", true},
		{"以逗号结尾", "接下来我会先读取配置文件，", true},
		{"以顿号结尾", "需要改动的地方有 A、B、C、", true},
		{"以左括号结尾", "参考实现见（", true},
		{"未闭合代码块", "修改如下:\n```go\nfunc main() {", true},
		{"孤立连字符(不在强信号集合内)", "-", false},
		{"正常收尾句号", "已完成后端改造。", false},
		{"正常收尾问号", "需要我继续吗？", false},
		{"正常收尾英文句点", "Done.", false},
		{"闭合代码块收尾", "改好了:\n```go\nfunc main() {}\n```", false},
		{"分隔线收尾", "以上是全部改动\n\n---", false},
		{"空正文", "   \n\t", false},
	}
	for _, c := range cases {
		got, reason := truncationHeuristic(c.text)
		if got != c.wantTrunc {
			t.Fatalf("%s: truncationHeuristic = %v(%s), want %v", c.name, got, reason, c.wantTrunc)
		}
		if got && reason == "" {
			t.Fatalf("%s: 判定截断时必须给出理由", c.name)
		}
	}
}

// 本地规则不需要模型调用、也不受「自动续跑」开关约束:
// 它是硬性截断(hardTruncationReason)之外的第二道确定性检查。
func TestAbnormalEndReasonHeuristicBeforeJudge(t *testing.T) {
	judgeCalls := 0
	judge := func() (bool, string) { judgeCalls++; return false, "" }
	resp := Resp{
		StreamDone:   true, // 上游把流包装成了"完整响应"
		FinishReason: "",
		Content:      "现在重写设置面板：单列分类布局、纯浅色主题、ClearType 清晰文字、热键冲突检测、托盘行为与取色键配置：",
	}
	if got := abnormalEndReason(&resp, false, judge); got == "" {
		t.Fatal("以冒号结尾的正文应判定为中断")
	}
	if judgeCalls != 0 {
		t.Fatalf("本地规则已定性,不应再调用语义判定,实际 %d 次", judgeCalls)
	}
}

// 续跑用尽时的提示只走确定性规则:不出网、不调模型。
func TestTruncationNoticeReason(t *testing.T) {
	open := Resp{StreamDone: true, FinishReason: "stop", Content: "配置项如下："}
	if got := truncationNoticeReason(&open); got == "" {
		t.Fatal("以冒号结尾应给出截断提示理由")
	}
	ok := Resp{StreamDone: true, FinishReason: "stop", Content: "全部改完,构建通过。"}
	if got := truncationNoticeReason(&ok); got != "" {
		t.Fatalf("正常收尾不应提示,得到 %q", got)
	}
	broken := Resp{StreamDone: false}
	if got := truncationNoticeReason(&broken); got == "" {
		t.Fatal("硬性截断应给出提示理由")
	}
}

// 语义判定仍要能兜住本地规则没覆盖的情况(如半截句子没有标点)。
func TestAbnormalEndReasonJudgeStillUsed(t *testing.T) {
	long := "我已经完成了设置面板的重构,重写之后包含单列分类布局、纯浅色主题、ClearType 清晰文字这几个部分"
	calls := 0
	judge := func() (bool, string) { calls++; return true, "句子在半截处停止" }
	resp := Resp{StreamDone: true, FinishReason: "stop", Content: long}
	if got := abnormalEndReason(&resp, true, judge); got == "" {
		t.Fatal("应采纳语义判定的中断结论")
	}
	if calls != 1 {
		t.Fatalf("语义判定应被调用 1 次,实际 %d 次", calls)
	}
}
