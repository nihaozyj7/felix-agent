package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

/* ================= 压缩失败:用户取消 vs 超时 =================
 *
 * 从前超时(单次摘要 2 分钟没返回)被当成「已取消压缩」:本轮一次压缩都没发生
 * (白等两分钟),下一轮原样重来,界面上三处都报「已取消压缩」,用户以为是自己点的。
 * 现在只有真取消才收口,超时一律降级继续。
 */

func TestCompactCanceledBy(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	deadlineCtx, cancel2 := context.WithTimeout(context.Background(), 0)
	defer cancel2()
	<-deadlineCtx.Done()

	cases := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"用户取消(错误里带 Canceled)", context.Background(), context.Canceled, true},
		{"用户取消(错误被包装)", context.Background(), fmt.Errorf("模型调用失败: %w", context.Canceled), true},
		{"父上下文已取消", canceledCtx, errors.New("任意错误"), true},
		{"单次摘要超时 → 不是取消(应降级)", context.Background(), context.DeadlineExceeded, false},
		{"超时被包装 → 不是取消", context.Background(), fmt.Errorf("读取失败: %w", context.DeadlineExceeded), false},
		{"普通失败 → 不是取消", context.Background(), errors.New("连接被重置"), false},
		{"没有 ctx 时只看错误", nil, context.Canceled, true},
		{"没有 ctx 的普通失败", nil, errors.New("boom"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := compactCanceledBy(c.ctx, c.err); got != c.want {
				t.Fatalf("compactCanceledBy() = %v, want %v", got, c.want)
			}
		})
	}
}
