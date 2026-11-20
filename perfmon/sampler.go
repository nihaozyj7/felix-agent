package perfmon

import (
	"runtime"
	"sync"
	"time"
)

/* ================= 后台资源采样 =================
 *
 * 每 interval 采样一次本进程,只在「看起来不对劲」时才落盘(见 shouldRecord),
 * 另外每 baselineEvery 必记一条,作为日志里的时序锚点。
 * 目的:卡顿发生后翻日志,能立刻分出是前端渲染卡还是后端在烧 CPU。
 */

const (
	// procCPUHighPct 单核占用百分比阈值(110 ≈ 1.1 个核心满载):持续超过它才记录
	procCPUHighPct = 50.0
	// procMemJumpMB 工作集相比上次记录的增长阈值
	procMemJumpMB = 200.0
	// baselineEvery 无异常时也强制记录的间隔
	baselineEvery = 10 * time.Minute
)

var (
	samplerOnce sync.Once
	// 采样器内部状态(单协程读写,无需锁)
	lastCPUMs   float64
	lastAt      time.Time
	lastRecord  time.Time
	lastRecWS   float64
	lastRecCPU  float64
	haveLastCPU bool
)

// StartSampler 启动后台资源采样;首次采样在 interval 之后(避开启动时的密集初始化)。
// 重复调用只有第一次生效;埋点未开启时不做任何事。
func StartSampler(interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	samplerOnce.Do(func() {
		go func() {
			defer func() { _ = recover() }() // 埋点协程绝不拖垮主程序
			t := time.NewTicker(interval)
			defer t.Stop()
			for range t.C {
				if !Enabled() {
					continue
				}
				sampleOnce(interval)
			}
		}()
	})
}

// sampleOnce 采样一次并按规则决定是否记录。
func sampleOnce(interval time.Duration) {
	now := time.Now()
	s := Sample()
	cpuMs, _ := s["cpuMs"].(float64)

	// 单核百分比:本区间 CPU 增量 / 区间时长
	cpuPct := 0.0
	if haveLastCPU && now.After(lastAt) {
		elapsed := float64(now.Sub(lastAt).Microseconds()) / 1000
		if elapsed > 0 {
			cpuPct = (cpuMs - lastCPUMs) / elapsed * 100
		}
	}
	lastCPUMs, lastAt, haveLastCPU = cpuMs, now, true

	ws, _ := s["wsMB"].(float64)
	if !shouldRecord(now, cpuPct, ws) {
		return
	}
	/* cpuPct 是「单核百分比」(1.1 个核心满载记作 110),不是占全机百分比;
	 * 只看它会误以为进程吃满了整机。再给 cpuPctAllCores(占全部核心)
	 * 与 cores,两者对照即可读出真实负载。 */
	s["cpuPct"] = round1(cpuPct)
	s["cores"] = runtime.NumCPU()
	s["cpuPctAllCores"] = round1(cpuPct / float64(runtime.NumCPU()))
	s["intervalS"] = int(interval / time.Second)
	Emit("proc", s)

	lastRecord, lastRecWS, lastRecCPU = now, ws, cpuPct
}

// shouldRecord 判断这次采样是否值得落盘。
func shouldRecord(now time.Time, cpuPct, wsMB float64) bool {
	if lastRecord.IsZero() {
		return true // 启动后第一条,给个锚点
	}
	if cpuPct >= procCPUHighPct {
		return true // CPU 高:可能是后端在忙
	}
	if lastRecWS > 0 && wsMB-lastRecWS >= procMemJumpMB {
		return true // 内存跳涨:可能是泄漏
	}
	return now.Sub(lastRecord) >= baselineEvery
}
