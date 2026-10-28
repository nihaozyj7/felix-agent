package main

import (
	"strings"
	"testing"

	"felix/agent"
)

func TestDynamicPreviewChars(t *testing.T) {
	cases := []struct {
		name     string
		pressure float64
		want     int
	}{
		{"压力为零给满额", 0, defaultPreviewChars},
		{"压力一半取中值", 0.5, (defaultPreviewChars + previewMinChars) / 2},
		{"压力拉满取末档", 1, previewMinChars},
		{"超出预算仍按下限", 2, previewMinChars},
		{"负压力视为宽松", -1, defaultPreviewChars},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			agent.SetContextPressure(c.pressure)
			defer agent.ResetContextPressure()
			if got := dynamicPreviewChars(); got != c.want {
				t.Fatalf("dynamicPreviewChars() = %d, want %d", got, c.want)
			}
		})
	}
}

func TestDynamicHeadTailScalesWithPressure(t *testing.T) {
	// 构造一个远超任何预览预算的长文本(全是不同字符,避免被当成重复行噪音)
	var sb strings.Builder
	for i := 0; sb.Len() < 20000; i++ {
		sb.WriteString(string(rune('a' + i%26)))
		if i%60 == 59 {
			sb.WriteRune('\n')
		}
	}
	text := sb.String()

	agent.ResetContextPressure()
	loose := dynamicHeadTail(text)
	agent.SetContextPressure(1)
	defer agent.ResetContextPressure()
	tight := dynamicHeadTail(text)

	if len([]rune(tight)) >= len([]rune(loose)) {
		t.Fatalf("压力拉满时预览应更短: loose=%d tight=%d", len([]rune(loose)), len([]rune(tight)))
	}
	if !strings.Contains(tight, "中段已省略") {
		t.Fatal("长文本预览应保留省略标记")
	}
}
