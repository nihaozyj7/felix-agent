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
 * 归因(为什么需要 perfMark):longtask 只能事后观察——主线程被占满时任何 JS
 * 都跑不起来,拿不到堆栈。所以只能在「可能引发大量 DOM 更新的入口」先记一条
 * mark(内存环形数组)并留名,长任务结束时取「任务开始前最近的那条 mark」作为
 * nearMark,日志里才回答得了「卡的时候正在做什么」。attribution
 * (containerType/containerSrc)在主文档里常常是空值,不能只依赖它。
 *
 * lowfps 的可判定特征:只有 fps 无法区分「稳定锁 60fps」(每帧约 16.7ms、
 * 均匀)与「锯齿状掉帧」(大半帧很快、个别帧 100ms+)。因此每个窗口额外记
 * 最长单帧 maxFrameMs、帧间隔中位数 frameP50、超 50ms 停顿的次数与总时长,
 * 并把「均匀 60fps」这种不需要修的形态标成 locked。
 *
 * 每条事件都带当时的界面状态(当前对话、消息数、是否流式),事后能直接对上
 * 「哪个对话、在干什么的时候卡的」。手动快照 Ctrl+Alt+P 额外让宿主转储
 * goroutine 分布,用来区分「前端卡」还是「后端 goroutine 堆积」。
 *
 * 开销约束:常驻的只有一个「每帧自增的 rAF 回调」与两个定时器;同类事件
 * 1.5 秒冷却 + 批量每 3 秒一次 RPC,埋点本身不会成为卡顿源。
 */

/** 事件类型 */
export type PerfKind = 'longtask' | 'loopLag' | 'lowfps' | 'snapshot' | 'startup';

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
/** 掉帧绝对下限(fps):低于它一律算卡顿。取 45 而不是早先的 20 —— 20fps 的下限
 *  等于允许把 20~44fps 的严重掉帧记成正常(本机稳态 60~73)。 */
const MIN_FPS_FLOOR = 45;
/** 稳态基线的滑动窗口长度(窗口数,约等于秒数)与最少样本数 */
const BASELINE_WINDOWS = 30;
const BASELINE_MIN_SAMPLES = 5;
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
/** 上一帧时间戳(算帧间隔;0 表示还没有基准) */
let lastFrameTs = 0;
/** 当前窗口内的帧间隔(ms):用于算最长单帧与中位数,窗口结束时清空 */
let frameGaps: number[] = [];
/** 单窗口最多保存的帧间隔数(240Hz 屏也够用;超出丢最早的) */
const MAX_GAPS = 320;

/** 关键路径标记(归因用):长任务结束后取「任务开始前最近的 mark」。
 *  只在可能引发大批 DOM 更新的入口调用,不做逐帧打点。 */
const MARK_KEEP = 24;
const marks: { name: string; ts: number }[] = [];
export function perfMark(name: string): void {
  /* 只记在内存环形数组里,**不调 performance.mark()**:归因走 markBefore 读的就是这个数组,
   * 原生 mark 条目没有任何读点(全仓无 getEntries 查询),而 performance.mark 会在浏览器
   * Performance Timeline 里留下不回收的条目 —— 流式期间它是每帧调用,纯白开销 + 常驻增长。 */
  marks.push({ name, ts: performance.now() });
  if (marks.length > MARK_KEEP) marks.shift();
}

/** 取 t(performance.now 口径)之前最近的 mark */
function markBefore(t: number): { name: string; agoMs: number } | null {
  for (let i = marks.length - 1; i >= 0; i--) {
    if (marks[i].ts <= t) return { name: marks[i].name, agoMs: Math.round(t - marks[i].ts) };
  }
  return null;
}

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

/** 一次性采样，复用现有批量上报。时间原点是页面导航，不是 Go 进程启动。 */
export function recordStartup(start: number, storeReady: number, mounted: number): void {
  requestAnimationFrame(() => {
    const input = document.querySelector('.composer-focus textarea:enabled:not([readonly])');
    const inputReadyMs = input ? Math.round(performance.now()) : undefined;
    push('startup', {
      navigationTs: Math.round(performance.timeOrigin),
      bootstrapAtMs: Math.round(start),
      initUIStoreMs: Math.round(storeReady - start),
      mountMs: Math.round(mounted - storeReady),
      inputReadyMs,
    });
  });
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
    // WebView2 的 paint 条目可能晚于挂载后第二帧才可读，等批量上报再取。
    const startup = batch.find(e => e.kind === 'startup');
    if (startup) {
      const fcp = performance.getEntriesByName('first-contentful-paint', 'paint')[0];
      if (fcp) startup.fcpMs = Math.round(fcp.startTime);
    }
    await app.PerfReport(JSON.stringify(batch));
  } catch {
    /* 埋点失败不打扰用户 */
  } finally {
    flushing = false;
  }
}

/** rAF 只负责计数:判定放到定时器里,主线程被饿死(rAF 完全停摆)时也能算出 0 帧。
 *  顺带累积帧间隔——窗口结束时据此算出最长单帧与中位数,用来区分
 *  「稳定锁 60fps」与「锯齿状掉帧」。 */
function frameTick(ts: number): void {
  if (document.visibilityState === 'visible') {
    frameCount++;
    if (lastFrameTs > 0) {
      const gap = ts - lastFrameTs;
      if (gap > 0) {
        if (frameGaps.length >= MAX_GAPS) frameGaps.shift();
        frameGaps.push(gap);
      }
    }
    lastFrameTs = ts;
  }
  requestAnimationFrame(frameTick);
}

/** 清空当前窗口的帧间隔采样(切后台/读完都要清,避免跨窗口串味) */
function resetFrameGaps(): void {
  frameGaps = [];
  lastFrameTs = 0;
}

/** 帧间隔统计:maxFrameMs=最长单帧,p50=中位数,gapCount/stallMs=超 50ms 停顿的次数与总时长 */
export function gapStats(
  gaps: number[] = frameGaps
): { frames: number; maxFrameMs: number; frameP50: number; gapCount: number; stallMs: number } {
  const sorted = [...gaps].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  let gapCount = 0;
  let stallMs = 0;
  for (const g of gaps) {
    if (g >= 50) {
      gapCount++;
      stallMs += g;
    }
  }
  return {
    frames: gaps.length,
    maxFrameMs: sorted.length ? Math.round(sorted[sorted.length - 1]) : 0,
    frameP50: sorted.length
      ? Math.round(sorted.length % 2 === 1 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2)
      : 0,
    gapCount,
    stallMs: Math.round(stallMs),
  };
}

/** 取中位数(数组按值排序的副本,不改动入参) */
export function median(values: number[]): number {
  const sorted = [...values].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 === 1 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

/** 判断一个低帧窗口是否只是「均匀的 60fps」(vsync 对齐/锁帧),而非锯齿掉帧。
 *  均匀锁帧时最长单帧也接近 16.7ms;真掉帧一定伴随远大于一帧的停顿。
 *  纯函数,导出以便独立验证。 */
export function isLockedFps(fps: number, maxFrameMs: number): boolean {
  return maxFrameMs < 20 && fps >= 55;
}

/** 帧率判定结果 baseline=近期稳态帧率,threshold=报警阈值 */
export interface FpsVerdict {
  baseline: number;
  threshold: number;
  low: boolean;
}

/** 根据「近期稳态样本」判定某一窗口的 fps 是否属于掉帧。
 *  纯函数(不碰 DOM):样本不足时返回 null 表示「还判断不了」。
 *  导出是为了能被独立验证 —— 掉帧误报的代价是整个 lowfps 事件失去意义。 */
export function fpsVerdict(fps: number, steady: number[]): FpsVerdict | null {
  if (steady.length < BASELINE_MIN_SAMPLES) return null;
  const baseline = median(steady);
  const threshold = Math.max(MIN_FPS_FLOOR, baseline * LOW_FPS_RATIO);
  return { baseline, threshold, low: fps < threshold };
}

/** 帧率评估:每秒算一次 fps,连续两个窗口低于「近期稳态帧率」的 60% 才上报。
 *
 *  基线为什么不能用「历史最高帧率」:高刷屏满帧能取到 121,阈值就被抬到 73,
 *  而 WebView2 的实际稳态只有 60~73 —— 常态帧率全被记成掉帧(日志里 75% 的
 *  lowfps 是这么来的)。改为近 BASELINE_WINDOWS 个窗口的中位数:它跟随本机
 *  当前的真实稳态,掉帧时中位数不会被自己拖低(低于 MIN_FPS_FLOOR 的窗口
 *  根本不进样本池,避免「一直掉帧 → 基线降低 → 不再报警」的自指)。 */
function startFpsProbe(): void {
  let last = performance.now();
  /** 近期稳态样本(只收达到 MIN_FPS_FLOOR 的窗口) */
  const steady: number[] = [];
  /** 见过的最高帧率:只作为 peakFps 附在事件里,不参与阈值计算 */
  let peak = 0;
  let lowStreak = 0;
  window.setInterval(() => {
    const now = performance.now();
    const elapsed = now - last;
    last = now;
    // 窗口不可见时浏览器会暂停 rAF,不能据此判断掉帧
    if (document.visibilityState !== 'visible') {
      frameCount = 0;
      lowStreak = 0;
      steady.length = 0; // 切回前台重新采稳态,否则后台的窗口会污染基线
      resetFrameGaps(); // 后台那一整段没有帧,不能算成本机掉帧
      return;
    }
    if (elapsed <= 0) return;
    const fps = Math.round((frameCount * 1000) / elapsed);
    frameCount = 0;
    const gaps = gapStats();
    resetFrameGaps();
    if (fps > peak) peak = fps;
    if (fps >= MIN_FPS_FLOOR) {
      steady.push(fps);
      if (steady.length > BASELINE_WINDOWS) steady.shift();
    }
    // 样本不足时(启动、刚切回前台)不判定:此时还不知道本机稳态是多少
    if (steady.length < BASELINE_MIN_SAMPLES) {
      lowStreak = 0;
      return;
    }
    const verdict = fpsVerdict(fps, steady);
    if (!verdict) {
      lowStreak = 0;
      return;
    }
    if (verdict.low) {
      lowStreak++;
      if (lowStreak >= LOW_FPS_STREAK) {
        /* locked:每帧都均匀(最长单帧 < 20ms)且 fps 已接近 60,是
         * 「60fps 锁定/垂直同步对齐」而不是锯齿掉帧,不需要修。 */
        const locked = isLockedFps(fps, gaps.maxFrameMs);
        push('lowfps', {
          fps,
          baseline: Math.round(verdict.baseline),
          threshold: Math.round(verdict.threshold),
          streak: lowStreak,
          winMs: Math.round(elapsed),
          peakFps: peak,
          frames: gaps.frames,
          maxFrameMs: gaps.maxFrameMs,
          frameP50: gaps.frameP50,
          gapCount: gaps.gapCount,
          stallMs: gaps.stallMs,
          ...(locked ? { locked: true } : {}),
        });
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
    if (lag >= LOOP_LAG_MS) {
      /* 迟到意味着本该触发的时刻(now - lag)起主线程被占住:取那一刻之前
       * 最近的 mark,与 longtask 的 nearMark 同一口径 */
      const near = markBefore(now - lag);
      push('loopLag', { lagMs: lag, ...(near ? { nearMark: near.name, markAgoMs: near.agoMs } : {}) });
    }
    expected = now + LOOP_PROBE_MS;
  }, LOOP_PROBE_MS);
}

/** longtask 的 attribution(主文档里常为空,取不到就不带该字段) */
function attributionFields(e: PerformanceEntry): PerfEvent {
  const list = (e as unknown as { attribution?: Array<Record<string, string>> }).attribution;
  if (!list || !list.length) return {};
  const a = list[0] ?? {};
  const out: PerfEvent = {};
  if (a.containerType) out.attrType = a.containerType;
  if (a.containerName) out.attrName = a.containerName;
  if (a.containerSrc) out.attrSrc = a.containerSrc;
  return out;
}

/** 长任务发生时的界面规模:DOM 节点数、运行中的动画数、样式规则总数。
 *  DOM 与动画数现算(毫秒级,且 push 自带 1.5 秒冷却限流);
 *  样式规则数变化很少,缓存 10 秒。 */
let styleRulesCache: { ts: number; n: number } | null = null;
function scaleFields(): PerfEvent {
  const now = performance.now();
  const out: PerfEvent = {};
  try {
    out.domNodes = document.querySelectorAll('*').length;
  } catch {
    /* 取不到就不带 */
  }
  try {
    out.animCount = typeof document.getAnimations === 'function' ? document.getAnimations().length : 0;
  } catch {
    /* 同上 */
  }
  if (!styleRulesCache || now - styleRulesCache.ts > 10000) {
    let n = 0;
    try {
      for (const sheet of Array.from(document.styleSheets)) {
        try {
          n += sheet.cssRules.length;
        } catch {
          /* 跨域样式表读不到规则数,跳过 */
        }
      }
    } catch {
      n = 0;
    }
    styleRulesCache = { ts: now, n };
  }
  out.styleRules = styleRulesCache.n;
  return out;
}

/** 长任务观察器(浏览器不支持时静默跳过)。
 *  只记时长等于没有信息:补上 attribution、当时的界面规模,以及
 *  「任务开始前最近的 perfMark」——最后一项是唯一能真正归因到操作的线索。 */
function startLongTaskProbe(): void {
  try {
    const po = new PerformanceObserver((list) => {
      for (const e of list.getEntries()) {
        if (e.duration < LONG_TASK_MS) continue;
        const near = markBefore(e.startTime);
        push('longtask', {
          longMs: Math.round(e.duration),
          ...(e.name && e.name !== 'self' ? { entry: e.name } : {}),
          ...attributionFields(e),
          ...scaleFields(),
          ...(near ? { nearMark: near.name, markAgoMs: near.agoMs } : {}),
        });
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
