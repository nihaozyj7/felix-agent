/**
 * 前端性能探测(卡顿诊断埋点)。
 *
 * 为什么需要它:Felix 卡顿的主因往往是**渲染进程主线程被占满**——此时
 * Go 侧的 CPU/内存一切正常,日志里什么也看不到。本模块常驻页面,自动捕捉
 * 三类信号并上报给宿主(写入 %AppData%\Felix\logs\perf-*.jsonl):
 *
 *  - longtask  一次任务占用主线程超过 150ms(PerformanceObserver)
 *  - loopLag   事件循环延迟:500ms 定时器实际迟到多少(主线程被饿死的直接证据)
 *  - lowfps    帧率持续低于「本机基线」的 60%:拖动窗口/打字掉帧的量化记录
 *
 * 三个探针各有盲区,必须并存:长任务抓「一次卡死」,loopLag 抓「卡完恢复时
 * 迟到多少」,lowfps 抓「虽然每帧都不长、但一直在掉帧」。掉帧判定用**相对基线**
 * 而不是绝对 60fps —— 120Hz 屏满帧是 121,固定阈值会把「121 掉到 50」这种
 * 明显卡顿判成正常。
 *
 * 每条事件都带当时的界面状态(当前对话、消息数、是否流式),事后能直接对上
 * 「哪个对话、在干什么的时候卡的」。手动快照 Ctrl+Alt+P 额外让宿主转储
 * goroutine 分布,用来区分「前端卡」还是「后端 goroutine 堆积」。
 *
 * 开销约束:常驻的只有一个「每帧自增的 rAF 回调」与两个定时器;同类事件
 * 1.5 秒冷却 + 批量每 3 秒一次 RPC,埋点本身不会成为卡顿源。
 */

/** 事件类型 */
export type PerfKind = 'longtask' | 'loopLag' | 'lowfps' | 'snapshot';

/** 上报的界面状态快照 */
export interface PerfProbeContext {
  /** 当前对话 id */
  conv?: string;
  /** 当前对话消息数 */
  msgs?: number;
  /** 是否有对话正在流式生成 */
  streaming?: boolean;
}

export interface PerfProbeOptions {
  /** 取当前界面状态(每批上报前调用一次,实现要足够轻) */
  getContext?: () => PerfProbeContext;
  /** 手动快照完成后的回调(用于提示用户「已记录」) */
  onManual?: (summary: string) => void;
}

/** 一次主任务占用主线程多久才值得记(ms):低于用户可感知阈值不记 */
const LONG_TASK_MS = 150;
/** 帧率评估窗口(ms) */
const FPS_WINDOW_MS = 1000;
/** 掉帧判定:低于「基线帧率 × 该比例」才算掉帧 */
const LOW_FPS_RATIO = 0.6;
/** 掉帧绝对下限:再高的基线也不低于这个帧数才算「能看」(约 20fps) */
const MIN_FPS_FLOOR = 20;
/** 连续几个窗口都掉帧才上报(滤掉一次性重排造成的单窗口抖动) */
const LOW_FPS_STREAK = 2;
/** 事件循环延迟探测周期与报警阈值(ms) */
const LOOP_PROBE_MS = 500;
const LOOP_LAG_MS = 250;
/** 批量上报周期(ms) */
const FLUSH_MS = 3000;
/** 同类事件冷却(ms):避免一次长时间卡顿刷出几十条 */
const COOLDOWN_MS = 1500;
/** 待上报队列上限:上报失败或持续卡顿时防内存增长 */
const MAX_QUEUE = 200;

type PerfEvent = Record<string, unknown>;

let started = false;
let queue: PerfEvent[] = [];
let flushing = false;
let ctxProvider: (() => PerfProbeContext) | null = null;
let manualHandler: ((summary: string) => void) | null = null;
const lastSent = new Map<string, number>();
/** rAF 帧计数(常驻开销就这一个) */
let frameCount = 0;

/** 堆内存(仅 Chromium 系提供 performance.memory,取不到就不带该字段) */
function heapFields(): PerfEvent {
  const mem = (performance as unknown as { memory?: { usedJSHeapSize: number; jsHeapSizeLimit: number } }).memory;
  if (!mem) return {};
  const mb = (n: number) => Math.round((n / 1048576) * 10) / 10;
  return { heapMB: mb(mem.usedJSHeapSize), heapLimitMB: mb(mem.jsHeapSizeLimit) };
}

/** 取当前界面状态(失败不影响上报) */
function contextFields(): PerfEvent {
  let ctx: PerfProbeContext = {};
  try {
    ctx = ctxProvider?.() ?? {};
  } catch {
    /* 状态提供者出错时按空处理 */
  }
  const out: PerfEvent = {};
  if (ctx.conv) out.conv = ctx.conv;
  if (typeof ctx.msgs === 'number') out.msgs = ctx.msgs;
  if (typeof ctx.streaming === 'boolean') out.streaming = ctx.streaming;
  return out;
}

/** 记一条事件(受同类冷却限制) */
function push(kind: PerfKind, fields: PerfEvent): void {
  const now = Date.now();
  if (now - (lastSent.get(kind) ?? 0) < COOLDOWN_MS) return;
  lastSent.set(kind, now);
  if (queue.length >= MAX_QUEUE) queue.shift();
  queue.push({ kind, uiTs: now, ...contextFields(), ...heapFields(), ...fields });
}

/** 立即把队列发给宿主(失败静默,不影响界面) */
async function flushNow(): Promise<void> {
  if (flushing || queue.length === 0) return;
  const app = window.go?.main?.App;
  if (!app?.PerfReport) {
    queue = []; // 纯前端预览模式(无宿主)时直接丢弃
    return;
  }
  const batch = queue;
  queue = [];
  flushing = true;
  try {
    await app.PerfReport(JSON.stringify(batch));
  } catch {
    /* 埋点失败不打扰用户 */
  } finally {
    flushing = false;
  }
}

/** rAF 只负责计数:判定放到定时器里,主线程被饿死(rAF 完全停摆)时也能算出 0 帧 */
function frameTick(): void {
  if (document.visibilityState === 'visible') frameCount++;
  requestAnimationFrame(frameTick);
}

/** 帧率评估:每秒算一次 fps,连续两个窗口低于基线 60% 才上报 */
function startFpsProbe(): void {
  let last = performance.now();
  /** 见过的最高帧率,近似本机满帧(120Hz 屏约 121,60Hz 屏约 60) */
  let baseline = 0;
  let lowStreak = 0;
  window.setInterval(() => {
    const now = performance.now();
    const elapsed = now - last;
    last = now;
    // 窗口不可见时浏览器会暂停 rAF,不能据此判断掉帧
    if (document.visibilityState !== 'visible') {
      frameCount = 0;
      lowStreak = 0;
      return;
    }
    if (elapsed <= 0) return;
    const fps = Math.round((frameCount * 1000) / elapsed);
    frameCount = 0;
    if (fps > baseline) baseline = fps;
    const threshold = Math.max(MIN_FPS_FLOOR, baseline * LOW_FPS_RATIO);
    if (fps < threshold) {
      lowStreak++;
      if (lowStreak >= LOW_FPS_STREAK) {
        push('lowfps', { fps, baseline, threshold: Math.round(threshold), streak: lowStreak, winMs: Math.round(elapsed) });
      }
    } else {
      lowStreak = 0;
    }
  }, FPS_WINDOW_MS);
}

/** 事件循环延迟:定时器实际比预期迟到多久 */
function startLoopProbe(): void {
  let expected = performance.now() + LOOP_PROBE_MS;
  window.setInterval(() => {
    const now = performance.now();
    const lag = Math.round(now - expected);
    if (lag >= LOOP_LAG_MS) push('loopLag', { lagMs: lag });
    expected = now + LOOP_PROBE_MS;
  }, LOOP_PROBE_MS);
}

/** 长任务观察器(浏览器不支持时静默跳过) */
function startLongTaskProbe(): void {
  try {
    const po = new PerformanceObserver((list) => {
      for (const e of list.getEntries()) {
        if (e.duration >= LONG_TASK_MS) {
          push('longtask', { longMs: Math.round(e.duration) });
        }
      }
    });
    po.observe({ entryTypes: ['longtask'] });
  } catch {
    /* 不支持 longtask 的环境(如旧 WebView2)只靠 loopLag/lowfps 兜底 */
  }
}

/** 手动快照:Ctrl+Alt+P,记录前端状态并让宿主转储 goroutine */
function manualSnapshot(): void {
  push('snapshot', { reason: 'manual' });
  const app = window.go?.main?.App;
  void flushNow();
  if (!app?.PerfDump) {
    manualHandler?.('已记录前端状态(宿主未提供现场转储)');
    return;
  }
  app
    .PerfDump()
    .then((msg: string) => manualHandler?.(msg || '已记录性能现场'))
    .catch(() => manualHandler?.('已记录前端状态'));
}

/** 启动探测(重复调用只有第一次生效) */
export function startPerfProbe(opts: PerfProbeOptions = {}): void {
  if (started) return;
  started = true;
  ctxProvider = opts.getContext ?? null;
  manualHandler = opts.onManual ?? null;

  startLongTaskProbe();
  startFpsProbe();
  startLoopProbe();
  requestAnimationFrame(frameTick);
  window.setInterval(() => void flushNow(), FLUSH_MS);

  window.addEventListener('keydown', (e: KeyboardEvent) => {
    // Ctrl+Alt+P:卡顿发生时抓现场(与设置快捷键 Ctrl+Alt+K 不冲突)
    if (e.ctrlKey && e.altKey && !e.shiftKey && (e.key === 'p' || e.key === 'P')) {
      e.preventDefault();
      manualSnapshot();
    }
  });
}
