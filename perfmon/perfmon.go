// Package perfmon 记录性能埋点(JSONL),用于事后诊断「卡顿」:谁慢、慢多少、当时在干什么。
//
// 与 ctxlog(上下文管理埋点)同构但目的不同:ctxlog 记每一轮必然发生的事件,
// perfmon **只记异常**——慢操作、掉帧、长任务、进程资源飙升。正常流畅时日志几乎不增长,
// 一旦卡顿,日志里就有对应时刻的现场。
//
// 设计要点:
//   - 异步写入(调用方永不阻塞、永不 panic),队列满时静默丢弃并计数;
//   - 按天分文件 perf-YYYY-MM-DD.jsonl,单文件超过 sizeLimit 后另起分片;
//   - 未调用 SetDir(或目录不可写)时全部埋点变为空操作,不影响主流程;
//   - 事件带 kind 字段,前端事件统一带 t(墙钟毫秒时间戳),便于和 Go 侧事件对齐。
package perfmon

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// queueSize 异步写入队列长度:远超正常速率(正常时几乎无事件),满了说明磁盘卡住。
	queueSize = 2048
	// sizeLimit 单文件大小上限(约 16MB)。
	sizeLimit = 16 << 20
	// DefaultSlowMS 慢操作默认阈值(毫秒):低于它不记,避免日志被常规操作淹没。
	DefaultSlowMS = 300.0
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
		file.Close()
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
		log.Printf("性能日志目录创建失败(%s): %v", d, err)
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
func Emit(kind string, fields map[string]any) {
	EmitConv("", kind, fields)
}

// EmitConv 记录一条带对话归属的事件(convId 为空时不写 conv 字段)。
func EmitConv(convId, kind string, fields map[string]any) {
	if !Enabled() {
		return
	}
	rec := make(map[string]any, len(fields)+4)
	for k, v := range fields {
		rec[k] = v
	}
	rec["t"] = time.Now().Format(time.RFC3339Nano)
	rec["ts"] = time.Now().UnixMilli()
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
			log.Printf("性能日志写入失败: %v", err)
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
			file.Close()
			file = nil
		}
		if date != fileDate {
			fileDate, fileSeq = date, 0
		} else {
			fileSeq++ // 同一天写满一个分片
		}
		name := fmt.Sprintf("perf-%s.jsonl", date)
		if fileSeq > 0 {
			name = fmt.Sprintf("perf-%s.%d.jsonl", date, fileSeq)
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

/* ================= 慢操作计时 ================= */

// Span 一段被计时的操作。Start 返回后调用方补字段,结束时调 End。
// 埋点关闭时 Start 返回 nil,所有方法对 nil 安全,调用方无需判断。
type Span struct {
	kind  string
	conv  string
	start time.Time
	minMS float64
	done  bool
	field map[string]any
}

// Start 开始计时。minMS 为 0 时用 DefaultSlowMS;负数表示「无论多快都记录」
// (用于每轮只发生一次、绝对值本身有意义的操作,如一次 LLM 请求)。
// fields 可为 nil。
func Start(kind string, minMS float64, fields map[string]any) *Span {
	if !Enabled() {
		return nil
	}
	if minMS == 0 {
		minMS = DefaultSlowMS
	}
	f := make(map[string]any, len(fields)+3)
	for k, v := range fields {
		f[k] = v
	}
	return &Span{kind: kind, start: time.Now(), minMS: minMS, field: f}
}

// Conv 标注这条 span 属于哪个对话。
func (s *Span) Conv(convId string) *Span {
	if s == nil {
		return nil
	}
	s.conv = convId
	return s
}

// Field 追加一个字段(End 前有效)。
func (s *Span) Field(k string, v any) *Span {
	if s == nil {
		return nil
	}
	s.field[k] = v
	return s
}

// Elapsed 返回已耗时(毫秒),不做记录。
func (s *Span) Elapsed() float64 {
	if s == nil {
		return 0
	}
	return float64(time.Since(s.start).Microseconds()) / 1000
}

// End 结束计时并按阈值决定是否记录,返回耗时毫秒。
// err 非空时无条件记录(失败的操作即使很快也值得知道)。重复调用只有第一次生效。
func (s *Span) End(err error) float64 {
	if s == nil || s.done {
		return 0
	}
	s.done = true
	ms := s.Elapsed()
	if err == nil && s.minMS >= 0 && ms < s.minMS {
		return ms
	}
	s.field["ms"] = math.Round(ms*10) / 10
	if err != nil {
		s.field["err"] = err.Error()
	}
	EmitConv(s.conv, s.kind, s.field)
	return ms
}
