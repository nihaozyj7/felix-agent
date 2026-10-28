package main

import "testing"

// TestNormalizeVideoSettings 校验视频能力设置的规范化:
// 模型列表只保留 models 中存在的项;代看模型必须落在列表内;帧率夹到 0.1~10。
func TestNormalizeVideoSettings(t *testing.T) {
	models := []string{"a", "b"}

	got := normalizeVideoModels([]string{"a", "zz", " a ", "", "b", "a"}, models)
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("normalizeVideoModels = %v, 期望 [a b]", got)
	}

	if h := normalizeVideoHelper("b", got); h != "b" {
		t.Fatalf("normalizeVideoHelper = %q, 期望 b", h)
	}
	if h := normalizeVideoHelper("zz", got); h != "" {
		t.Fatalf("不在视频模型列表内的代看模型应清空,得到 %q", h)
	}

	cases := []struct{ in, want float64 }{
		{0, defaultVideoFps},
		{-1, defaultVideoFps},
		{0.05, minVideoFps},
		{2, 2},
		{99, maxVideoFps},
	}
	for _, c := range cases {
		if v := normalizeVideoFps(c.in); v != c.want {
			t.Fatalf("normalizeVideoFps(%v) = %v, 期望 %v", c.in, v, c.want)
		}
	}
}
