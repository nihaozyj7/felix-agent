package agent

import (
	"errors"
	"testing"
)

func TestIsContextOverflowError(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		{"OpenAI 错误码", "API error 400: context_length_exceeded", true},
		{"OpenAI 措辞", "This model's maximum context length is 65536 tokens", true},
		{"窗口措辞", "the request exceeds the context window of this model", true},
		{"网关 413", "413 request too large", true},
		{"token 过多", "too many tokens in request", true},
		{"Anthropic", "prompt is too long: 210000 tokens > 200000 maximum", true},
		{"超时不算超窗", "context deadline exceeded", false},
		{"取消不算超窗", "context canceled", false},
		{"普通网络错误", "dial tcp 10.0.0.1:443: connect: connection refused", false},
		{"鉴权错误", "401 invalid api key", false},
		{"空错误", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var err error
			if c.msg != "" {
				err = errors.New(c.msg)
			}
			if got := IsContextOverflowError(err); got != c.want {
				t.Fatalf("IsContextOverflowError(%q) = %v, want %v", c.msg, got, c.want)
			}
		})
	}
}
