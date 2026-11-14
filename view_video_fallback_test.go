package main

import (
	"fmt"
	"strings"
	"testing"
)

// 降级抽帧的均匀取样:帧多时按步长跳选,帧少时原样返回。
func TestEvenlyPickFrames(t *testing.T) {
	if got := evenlyPickFrames(nil, 6); len(got) != 0 {
		t.Fatalf("空列表应返回空,got %v", got)
	}
	short := []string{"a", "b", "c"}
	if got := evenlyPickFrames(short, 6); strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("不足 n 张应原样返回,got %v", got)
	}
	many := make([]string, 60)
	for i := range many {
		many[i] = fmt.Sprintf("f%d", i)
	}
	got := evenlyPickFrames(many, 6)
	if len(got) != 6 {
		t.Fatalf("应取 6 张,got %d", len(got))
	}
	if got[0] != "f0" || got[5] != "f50" {
		t.Fatalf("取样应覆盖首尾,got %v", got)
	}
}
