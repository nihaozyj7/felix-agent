package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestJSONStringSizeMatchesMarshal 估算值必须与 json.Marshal 的真实字节数口径一致。
// 漏算 HTML 转义(< > & → \u003c 等 6 字节)会让 maxRequestPayloadBytes 护栏对
// HTML/JSX/含 && 的代码低估到 1/6,护栏形同虚设。
func TestJSONStringSizeMatchesMarshal(t *testing.T) {
	cases := []string{
		"",
		"hi",
		"<div class=\"a\">b & c</div>",
		strings.Repeat("<a href=\"x\">&amp;</a>", 20),
		"含中文与 emoji 😀",
		"tab\there\nnew\rline",
		"\u0001\u0002",
		"invalid utf8: \xff\xfe",
	}
	for _, s := range cases {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("marshal %q: %v", s, err)
		}
		if got := jsonStringSize(s); got != len(want) {
			t.Errorf("jsonStringSize(%q) = %d, json.Marshal = %d", s, got, len(want))
		}
	}
}

// TestPayloadBytesCountsHTMLEscape 护栏必须把 HTML 转义后的体积算进去。
func TestPayloadBytesCountsHTMLEscape(t *testing.T) {
	html := strings.Repeat("<p>", 1<<16) // 64K 个 "<p>" → 每字符转义成 6 字节
	msgs := []map[string]any{{"role": "user", "content": html}}
	got := PayloadBytes(msgs)
	if got < len(html)*4 {
		t.Fatalf("PayloadBytes = %d, 明显低估了 HTML 转义后的体积", got)
	}
}
