package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"time"

	"felix/perfmon"
)

/* ================= 性能埋点 =================
 *
 * 定位:卡顿发生时能直接翻日志看出「谁慢、慢多少、当时在干什么」。
 * 与 ctxlog 的区别:ctxlog 记每轮必发事件(上下文占用),perfmon 只记异常
 * (慢操作、掉帧、长任务、进程资源飙升),流畅时日志几乎不增长。
 *
 * 日志写入 %AppData%\Felix\logs\perf-YYYY-MM-DD.jsonl,事件类型(kind):
 *   tool.*      工具执行超过阈值(含工具名、入参摘要)
 *   git.commit  影子仓库提交耗时
 *   llm.request 一次 LLM 请求的总时长与首字节延迟(每轮必记)
 *   uistate     前端状态落盘耗时
 *   proc        主进程资源采样(CPU 高 / 内存跳涨 / 10 分钟基线)
 *   ui.frame    前端掉帧与长任务(由前端上报)
 *   ui.snapshot 前端状态快照(手动或自动触发)
 *   dump        goroutine / 堆现场转储
 */

// perfPayloadLimit 前端单次上报的体积上限(超过直接拒绝,防止误刷爆日志)
const perfPayloadLimit = 64 << 10

// initPerfLog 按设置初始化性能埋点目录(应用启动时调用一次)。
func (a *App) initPerfLog() {
	cfg := a.loadSettings()
	if cfg.DisablePerfLog || cfg.DisableCtxLog { // 已有「上下文埋点」开关时一并尊重,避免两套日志开关让用户困惑
		perfmon.SetDir("")
		return
	}
	dir, err := appDir()
	if err != nil {
		perfmon.SetDir("")
		return
	}
	perfmon.SetDir(filepath.Join(dir, "logs"))
	perfmon.StartSampler(time.Minute)
}

// PerfLogDir 返回性能埋点所在目录(供前端展示与「打开日志目录」)。
func (a *App) PerfLogDir() string {
	dir, err := appDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "logs")
}

// PerfReport 接收前端上报的性能事件(JSON 对象或对象数组)。
// kind 统一加 "ui." 前缀,避免与前端的字段冒充后端事件;返回空串表示成功。
func (a *App) PerfReport(payload string) string {
	if !perfmon.Enabled() {
		return ""
	}
	if payload == "" {
		return "空事件"
	}
	if len(payload) > perfPayloadLimit {
		return "事件体积过大,已丢弃"
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(payload), &list); err != nil {
		var one map[string]any
		if err2 := json.Unmarshal([]byte(payload), &one); err2 != nil {
			return "事件格式错误"
		}
		list = []map[string]any{one}
	}
	for _, ev := range list {
		if ev == nil {
			continue
		}
		kind, _ := ev["kind"].(string)
		delete(ev, "kind")
		if kind == "" {
			kind = "event"
		}
		if v, ok := ev["uiTs"]; ok {
			ev["reportedTs"] = v // 前端自己的时间戳保留在单独字段,便于和后端落盘时间对比
			delete(ev, "uiTs")
		}
		perfmon.Emit("ui."+kind, ev)
	}
	return ""
}

// PerfDump 转储当前进程现场(goroutine 数量分布 + 堆统计)并写入性能日志,
// 返回一行摘要供前端提示。用于「此刻正在卡」时手动抓现场:卡顿若是后端
// goroutine 堆积(死循环、锁等待)造成,这里能直接看出是哪个函数。
func (a *App) PerfDump() string {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	// 字段统一带 go 前缀:前端上报的 heapMB 是 JS 堆,两者含义不同不能同名
	fields := map[string]any{
		"goroutines": runtime.NumGoroutine(),
		"goHeapMB":   float64(mem.HeapAlloc) / (1 << 20),
		"goSysMB":    float64(mem.Sys) / (1 << 20),
		"numGC":      mem.NumGC,
		"gcPauseMs":  float64(mem.PauseTotalNs) / 1e6,
	}
	// goroutine 按当前执行的函数聚合:数量最多的排在前面(栈文本本身太大,不全量落盘)
	top := goroutineTop()
	if len(top) > 0 {
		fields["top"] = top
	}
	perfmon.Emit("dump", fields)

	msg := strings.Join(top[:minInt(len(top), 3)], "; ")
	if msg == "" {
		msg = "已记录现场"
	}
	return "已记录性能现场:" + msg
}

// goroutineTop 把 goroutine 转储按「顶层调用函数」聚合,返回 "函数 × 数量" 列表(降序,最多 10 项)。
func goroutineTop() []string {
	var buf bytes.Buffer
	// debug=2:每个 goroutine 一段完整栈("goroutine N [state]:" 之后是函数行);
	// debug=1 的聚合格式首行是 "N @ 0x..." 地址串,拿不到函数名
	if err := pprof.Lookup("goroutine").WriteTo(&buf, 2); err != nil {
		return nil
	}
	counts := map[string]int{}
	// 每个 goroutine 段以 "goroutine N [state]:" 开头,紧随其后的一行就是它当前执行的函数
	lines := strings.Split(buf.String(), "\n")
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "goroutine ") {
			continue
		}
		for j := i + 1; j < len(lines) && j <= i+2; j++ {
			name := strings.TrimSpace(lines[j])
			if name == "" || strings.HasPrefix(name, "created by") {
				continue
			}
			counts[name]++
			break
		}
	}
	type kv struct {
		name string
		n    int
	}
	arr := make([]kv, 0, len(counts))
	for name, n := range counts {
		arr = append(arr, kv{name, n})
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].n != arr[j].n {
			return arr[i].n > arr[j].n
		}
		return arr[i].name < arr[j].name
	})
	out := make([]string, 0, 10)
	for i := 0; i < len(arr) && i < 10; i++ {
		out = append(out, arr[i].name+" × "+strconv.Itoa(arr[i].n))
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
