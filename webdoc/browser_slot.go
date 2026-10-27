package webdoc

/* 本文件 = 浏览器抓取入口 + 实例名额控制。
 *
 * 无头浏览器进程很重(每个实例 8~10 个进程、数百 MB 内存),并发抓取同时起多个
 * 实例会迅速吃满 CPU/内存。这里用一个容量为 1 的 channel 做全局互斥:并发抓取
 * 排队等名额,而不是叠加进程。排队本身受 ctx 约束,等不到就返回超时。
 */

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
)

// browserSlot 全局唯一名额。
var browserSlot = make(chan struct{}, 1)

// browserInUse 当前正在运行的无头浏览器数量。
var browserInUse atomic.Int32

// browserPeak 历史并发峰值(测试用它断言互斥生效)。
var browserPeak atomic.Int32

// acquireBrowserSlot 抢占唯一的浏览器名额(受 ctx 约束)。
func acquireBrowserSlot(ctx context.Context) error {
	select {
	case browserSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	n := browserInUse.Add(1)
	for {
		peak := browserPeak.Load()
		if n <= peak || browserPeak.CompareAndSwap(peak, n) {
			break
		}
	}
	return nil
}

// releaseBrowserSlot 归还浏览器名额。
func releaseBrowserSlot() {
	browserInUse.Add(-1)
	<-browserSlot
}

// fetchViaBrowser 用无头浏览器渲染页面并转成 Markdown。
func fetchViaBrowser(ctx context.Context, target string, maxChars int) (*Result, error) {
	bin, err := browserBinary()
	if err != nil {
		return nil, err
	}
	// 全局单实例:排队等名额,避免并发抓取叠起多个浏览器实例
	if err := acquireBrowserSlot(ctx); err != nil {
		return nil, fmt.Errorf("等待无头浏览器空闲失败: %w", err)
	}
	defer releaseBrowserSlot()

	html, finalURL, err := renderPage(ctx, bin, target)
	if err != nil {
		return nil, err
	}
	doc := &httpDoc{status: http.StatusOK, finalURL: finalURL, body: html, contentType: "text/html; charset=utf-8"}
	title, markdown := docToMarkdown(doc)
	res := &Result{
		URL:        finalURL,
		Title:      title,
		Markdown:   markdown,
		StatusCode: http.StatusOK,
		Note:       "已用无头浏览器渲染(执行 JS 后取 DOM)",
	}
	clipResult(res, maxChars)
	return res, nil
}
