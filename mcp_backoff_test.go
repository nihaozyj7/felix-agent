package main

import (
	"testing"
	"time"
)

// TestMCPReconnectBackoff 校验失败退避曲线:首两次 1 分钟,之后翻倍并封顶 10 分钟。
// 退避是「连不上的 server 不要每 60s 重新拉起子进程」的核心,曲线变了要能立刻发现。
func TestMCPReconnectBackoff(t *testing.T) {
	cases := []struct {
		fails int
		want  time.Duration
	}{
		{0, time.Minute},
		{1, time.Minute},
		{2, 2 * time.Minute},
		{3, 4 * time.Minute},
		{4, 8 * time.Minute},
		{5, mcpMaxReconnectBackoff},
		{9, mcpMaxReconnectBackoff},
		{100, mcpMaxReconnectBackoff},
	}
	for _, c := range cases {
		if got := mcpReconnectBackoff(c.fails); got != c.want {
			t.Fatalf("fails=%d 退避 = %v,期望 %v", c.fails, got, c.want)
		}
	}
}
