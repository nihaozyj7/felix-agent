package agent

import (
	"encoding/json"
	"testing"
)

// TestArgFingerprint 参数指纹:同工具同参数稳定、不同参数/不同工具必须区分。
// 埋点靠它识别「同一调用被重复执行」(工具循环、压缩后重跑命令)。
func TestArgFingerprint(t *testing.T) {
	a := argFingerprint("read", json.RawMessage(`{"path":"a.go"}`))
	b := argFingerprint("read", json.RawMessage(`{"path":"a.go"}`))
	if a != b {
		t.Fatalf("同工具同参数指纹应相同: %s != %s", a, b)
	}
	if len(a) != 16 {
		t.Fatalf("指纹应为 16 位十六进制, got %q", a)
	}
	if got := argFingerprint("read", json.RawMessage(`{"path":"b.go"}`)); got == a {
		t.Errorf("不同参数指纹应不同, got %s", got)
	}
	if got := argFingerprint("grep", json.RawMessage(`{"path":"a.go"}`)); got == a {
		t.Errorf("不同工具指纹应不同, got %s", got)
	}
}
