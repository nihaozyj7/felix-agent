package main

import (
	"strings"
	"testing"
)

// edit 的参数错与匹配错都要把模型推回 read:空 old / 找不到原文时盲改只会越改越乱。
func TestEditErrorHintsPointToRead(t *testing.T) {
	if _, _, _, err := applyReplace("abc\n", "", "x", false); err == nil || !strings.Contains(err.Error(), "read") {
		t.Fatalf("空 old 的报错应引导 read,got %v", err)
	}
	if _, _, _, err := applyReplace("abc\n", "zzz", "x", false); err == nil || !strings.Contains(err.Error(), "read") {
		t.Fatalf("未找到原文的报错应引导 read,got %v", err)
	}
}
