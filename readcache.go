package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"felix/agent"
)

/* ---------------- 重复读取去重 ---------------- */

// 模型在长任务里反复 read 同一文件是常见浪费(改完回头看、换行号区间再确认、
// 「再确认一下」)。文件自上次读取后没变过,内容就与上文完全一致,
// 再贴一遍整段文件纯属烧 token。
//
// 去重规则刻意做得保守:
//   - 只在「同一对话 + 同一路径 + 同一行号区间 + 文件 size/mtime 都没变」时命中;
//   - 每次命中后会删掉记录,即同一位置最多只提示一次——万一上文那段内容
//     已被摘要/微压缩清理,模型再读一次就能拿到全文,不会陷入「反复读到占位」的死循环;
//   - 任何写操作后整对话的读取记录立即失效(见 forgetReads)。

type readSeenKey struct {
	conv string
	path string
	rng  string
}

type readSeenStamp struct {
	size  int64
	mtime int64
}

var readSeenCache = struct {
	sync.Mutex
	m map[readSeenKey]readSeenStamp
}{m: make(map[readSeenKey]readSeenStamp)}

// dedupMinRunes 原文短于该长度时不去重:占位提示本身也要几十字,
// 短结果直接再贴一遍比给一句提示更省也更清楚。
const dedupMinRunes = 400

// dedupRead 决定 read 的返回文本:命中「文件未变」就返回一行提示,否则登记本次读取并原样返回。
//
// 轮末摘要子 agent 例外(agent.SummaryAgent(ctx)):它与主 agent 共用同一个对话 id,
// 但两边的上文完全不相干 —— 命中去重会让子 agent 拿到「未变化」而没有正文(核对能力失效),
// 登记又会让主 agent 下一轮读到「未变化」而上文里根本没有这段(历史已被摘要替换)。
// 所以子 agent 一律不查不登,只拿全文。
func dedupRead(ctx context.Context, full string, start, end int, content string) string {
	conv := agent.ConvId(ctx)
	if conv == "" || agent.SummaryAgent(ctx) || len([]rune(content)) <= dedupMinRunes {
		return content
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return content
	}
	key := readSeenKey{conv: conv, path: strings.ToLower(full), rng: fmt.Sprintf("%d-%d", start, end)}
	size, mtime := info.Size(), info.ModTime().UnixNano()

	readSeenCache.Lock()
	prev, seen := readSeenCache.m[key]
	if seen && prev.size == size && prev.mtime == mtime {
		delete(readSeenCache.m, key)
		readSeenCache.Unlock()
		return fmt.Sprintf("【读取结果未变化】该文件自上次读取后未被修改,内容与上一次 read(同一路径%s)完全一致,不再重复回填(原结果 %d 字符)。若上文那段内容已被清理,直接再调用一次 read 即可拿到全文。", rangeLabel(start, end), len([]rune(content)))
	}
	readSeenCache.m[key] = readSeenStamp{size: size, mtime: mtime}
	readSeenCache.Unlock()
	return content
}

// rangeLabel 描述行号区间,用于提示文本里让模型认得出是「哪一次读取」。
func rangeLabel(start, end int) string {
	switch {
	case start > 0 && end > 0:
		return fmt.Sprintf(",行 %d-%d", start, end)
	case start > 0:
		return fmt.Sprintf(",从第 %d 行起", start)
	case end > 0:
		return fmt.Sprintf(",到第 %d 行为止", end)
	default:
		return ""
	}
}

// forgetReads 写操作成功后清掉该对话的全部读取记录:文件内容已变,
// 旧的 size/mtime 不再是「内容未变」的证据。
func forgetReads(ctx context.Context) {
	conv := agent.ConvId(ctx)
	if conv == "" {
		return
	}
	readSeenCache.Lock()
	for k := range readSeenCache.m {
		if k.conv == conv {
			delete(readSeenCache.m, k)
		}
	}
	readSeenCache.Unlock()
}
