package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCallLLMVisionEmptyContent 校验读图模型返回空结论时报错,
// 而不是把空串当成功回填(否则工具结果会变成「结论如下:」后面什么都没有)。
func TestCallLLMVisionEmptyContent(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "空 content", body: `{"choices":[{"message":{"content":""}}]}`},
		{name: "仅空白 content", body: `{"choices":[{"message":{"content":"  \n\t "}}]}`},
		{name: "缺 content 字段", body: `{"choices":[{"message":{}}]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()

			out, err := callLLMVision(context.Background(), srv.Client(), srv.URL, "sk-test",
				"vision-helper", "描述这张图", "data:image/png;base64,AAA")
			if err == nil {
				t.Fatalf("空结论应报错,实际返回 %q", out)
			}
			if !strings.Contains(err.Error(), "空结论") {
				t.Errorf("错误文案应说明是空结论,实际 %q", err.Error())
			}
		})
	}
}
