// Package ctxlog 记录上下文管理的结构化埋点(JSONL),用于事后分析压缩策略的实际效果。
//
// 设计要点:
//   - 只写「上下文管理」相关事件(request / round / llm / compact / tool_result /
//     request_end),不记对话正文,避免日志膨胀与隐私问题;
//   - 异步写入(调用方永不阻塞、永不 panic),队列满时静默丢弃并计数;
//   - 按天分文件 ctx-YYYY-MM-DD.jsonl,单文件超过 sizeLimit 后另起
//     ctx-YYYY-MM-DD.<n>.jsonl;
//   - 未调用 SetDir(或目录不可写)时全部埋点变为空操作,不影响主流程。
package ctxlog

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// queueSize 异步写入队列长度:远超正常速率,满了说明磁盘卡住,直接丢弃。
	queueSize = 4096
	// sizeLimit 单文件大小上限(约 32MB,足够容纳数千次请求的埋点)。
	sizeLimit = 32 << 20
)

var (
	mu       sync.Mutex
	dir      string   // 日志目录(空 = 关闭)
	file     *os.File // 当前写入文件
	fileDate string   // 当前文件对应的日期(yyyy-mm-dd)
	fileSeq  int      // 当天第几个分片(0 = 无后缀)
	fileSize int64    // 当前文件已写字节数
	dropped  atomic.Int64
	queue    chan map[string]any
	once     sync.Once
	warned   atomic.Bool
)

// SetDir 设置日志目录并启动写入协程(重复调用只更新目录)。
// 目录为空表示关闭埋点。目录创建失败时静默关闭。
func SetDir(d string) {
	mu.Lock()
	dir = d
	if file != nil {
		_ = file.Close()
		file = nil
	}
	fileDate, fileSeq, fileSize = "", 0, 0
	mu.Unlock()
	if d == "" {
		return
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		mu.Lock()
		dir = ""
		mu.Unlock()
		log.Printf("上下文日志目录创建失败(%s): %v", d, err)
		return
	}
	once.Do(func() {
		queue = make(chan map[string]any, queueSize)
		go writer()
	})
}

// Enabled 报告埋点是否开启。
func Enabled() bool {
	mu.Lock()
	defer mu.Unlock()
	return dir != ""
}

// Emit 记录一条事件:kind 为事件类型,fields 为附加字段(值需可 JSON 序列化)。
// 永不阻塞、永不 panic;埋点关闭时为空操作。
func Emit(convId, kind string, fields map[string]any) {
	if !Enabled() {
		return
	}
	rec := make(map[string]any, len(fields)+4)
	for k, v := range fields {
		rec[k] = v
	}
	rec["t"] = time.Now().Format(time.RFC3339Nano)
	rec["kind"] = kind
	if convId != "" {
		rec["conv"] = convId
	}
	select {
	case queue <- rec:
	default:
		dropped.Add(1)
	}
}

// Dropped 返回因队列满而丢弃的事件数(测试与自检用)。
func Dropped() int64 { return dropped.Load() }

// writer 单协程串行写文件:避免多 goroutine 竞争文件句柄。
func writer() {
	for rec := range queue {
		if err := writeOne(rec); err != nil && warned.CompareAndSwap(false, true) {
			log.Printf("上下文日志写入失败: %v", err)
		}
	}
}

func writeOne(rec map[string]any) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return nil // 单条序列化失败直接跳过,不影响后续
	}
	line = append(line, '\n')

	mu.Lock()
	defer mu.Unlock()
	if dir == "" {
		return nil
	}
	now := time.Now()
	date := now.Format("2006-01-02")
	if file == nil || date != fileDate || fileSize+int64(len(line)) > sizeLimit {
		if file != nil {
			_ = file.Close()
			file = nil
		}
		if date != fileDate {
			// 跨天:分片序号归零
			fileDate, fileSeq = date, 0
		} else {
			fileSeq++ // 同一天写满一个分片
		}
		name := fmt.Sprintf("ctx-%s.jsonl", date)
		if fileSeq > 0 {
			name = fmt.Sprintf("ctx-%s.%d.jsonl", date, fileSeq)
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		file = f
		fileSize = 0
	}
	n, err := file.Write(line)
	fileSize += int64(n)
	return err
}

// Flush 等待队列中的事件写完(测试与退出前调用;最多等待 timeout)。
func Flush(timeout time.Duration) {
	if queue == nil {
		return
	}
	deadline := time.Now().Add(timeout)
	for len(queue) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// 再给写入协程一点时间落盘
	time.Sleep(20 * time.Millisecond)
}
