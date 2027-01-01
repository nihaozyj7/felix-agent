package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"felix/agent"
)

// 按实际返回的页(含版本和续读位置)去重,不依赖可能相同的文件大小/时间戳。
// 大文件不计算全文件版本,命中只说明本页相同,不能推断其余部分未变。
type readSeenKey struct {
	conv, path string
	readRange
}

var readSeenCache = struct {
	sync.Mutex
	m map[readSeenKey][sha256.Size]byte
}{m: make(map[readSeenKey][sha256.Size]byte)}

const (
	dedupMinRunes      = 400
	maxReadSeenEntries = 4096
)

func readCachePath(full string) string {
	p := filepath.Clean(full)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// dedupReadPage 返回本页正文或一次性占位;版本、范围与续读位置始终随页返回。
func dedupReadPage(ctx context.Context, full string, r readRange, force bool, page textPage) string {
	out := page.header + page.body + page.footer
	n := utf8.RuneCountInString(page.body)
	conv := agent.ConvId(ctx)
	if conv == "" || n <= dedupMinRunes {
		return out
	}
	key := readSeenKey{conv, readCachePath(full), r}
	digest := sha256.Sum256([]byte(out))
	readSeenCache.Lock()
	defer readSeenCache.Unlock()
	prev, seen := readSeenCache.m[key]
	if !force && seen && prev == digest {
		// 同一页最多连续提示一次,上文被摘要/微压缩清理后再读就有正文。
		delete(readSeenCache.m, key)
		return page.header + fmt.Sprintf("【读取结果未变化】本页与上次相同(%d 字符),再次 read 或传 force=true 可取回正文。", n) + page.footer
	}
	// 淘汰只影响命中率;不长期保留任意多的历史路径和区间。
	if !seen && len(readSeenCache.m) >= maxReadSeenEntries {
		for k := range readSeenCache.m {
			delete(readSeenCache.m, k)
			break
		}
	}
	readSeenCache.m[key] = digest
	return out
}

// forgetReadPath 写入后使该路径的所有页失效,其余文件不受影响。
func forgetReadPath(ctx context.Context, full string) {
	forgetReadEntries(agent.ConvId(ctx), readCachePath(full))
}

func forgetReadsByConv(conv string) {
	forgetReadEntries(conv, "")
}

func forgetReadEntries(conv, path string) {
	if conv == "" {
		return
	}
	readSeenCache.Lock()
	defer readSeenCache.Unlock()
	for k := range readSeenCache.m {
		if k.conv == conv && (path == "" || path == k.path) {
			delete(readSeenCache.m, k)
		}
	}
}
