/** 工具活动行的短耗时。运行中首秒保留状态，完成后才显示毫秒。 */
export function toolDuration(ms: number | undefined, running: boolean): string {
  if (running && (!ms || ms < 1000)) return '执行中';
  if (ms == null || ms < 0) return '';
  if (ms < 1000) return ms ? `${ms} ms` : '<1 ms';
  if (ms < 60000) return `${running ? Math.floor(ms / 1000) : (ms / 1000).toFixed(1)} s`;
  return formatDuration(ms);
}

/**
 * 耗时文本格式化(单位自适应)
 *
 * 一处实现替代散落在各处的 `(ms / 1000).toFixed(1) + ' s'`,让长耗时不再
 * 「全显示秒」:
 *  - < 1 秒:毫秒 →「320 毫秒」
 *  - < 1 分钟:秒 →「8 秒」/「12.4 秒」(tenths 保留一位小数,流式实时计时用)
 *  - < 1 小时:分 + 秒 →「1 分 20 秒」(整分时只显示「2 分」)
 *  - ≥ 1 小时:时 + 分 →「1 小时 5 分」/「3 小时」
 *
 * @param ms 毫秒(<=0 / 非法值返回「0 秒」)
 * @param tenths 秒级是否保留一位小数(调用方需要更细的实时反馈时传 true)
 */
export function formatDuration(ms: number, tenths = false): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0 秒';

  if (ms < 1000) return `${Math.round(ms)} 毫秒`;

  if (ms < 60_000) {
    return tenths ? `${trimZero(ms / 1000, 1)} 秒` : `${Math.round(ms / 1000)} 秒`;
  }

  /* 分钟以上按整数秒分解:先四舍五入到整秒再进位,避免出现「1 分 60 秒」 */
  const total = Math.round(ms / 1000);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) return m > 0 ? `${h} 小时 ${m} 分` : `${h} 小时`;
  return s > 0 ? `${m} 分 ${s} 秒` : `${m} 分`;
}

/**
 * 计时文本(紧凑秒表读数):「9:14:3」/「14:3」/「0:5」。
 *
 * 格式 = 时:分:秒,只有 ≥1 小时才带时,各段**不补零**(用户指定的 `9:14:3` 形态)。
 * 与 formatDuration 的分工:那是给人读的自然语言(「1 分 20 秒」),适合正文;气泡右下角
 * 「时钟图标 + 耗时」旁边还要报速率,要的是一眼能比、宽度稳定的读数,所以单列这个函数。
 *
 * 秒向下取整(秒表口径):向上取整会在 59.6s 时先跳到「1 分」,读数看起来倒回了。
 *
 * @param ms 毫秒(<=0 / 非法值返回「0:0」)
 */
export function formatHms(ms: number): string {
  const total = Number.isFinite(ms) && ms > 0 ? Math.floor(ms / 1000) : 0;
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  return h > 0 ? `${h}:${m}:${s}` : `${m}:${s}`;
}

/** 保留 digits 位小数并去掉多余的 0(12.0 → 12,1.50 → 1.5) */
function trimZero(n: number, digits: number): string {
  return String(Number(n.toFixed(digits)));
}

/**
 * 紧凑计时文本(等宽排版用,单位恒定不跳动):「00:12」/「01:05:30」。
 *
 * 与 formatDuration 的分工:`formatDuration` 是给人读的自然语言长文案(「1 分 20 秒」),
 * 适合气泡内宽松位置;历史栏这种只有几十像素的窄位必须定宽,秒数每秒都在追加以外
 * 的长度不变,否则标题会被反复挤动。
 *
 * @param ms 毫秒(<=0 / 非法值返回「00:00」)
 */
export function formatClock(ms: number): string {
  const total = Number.isFinite(ms) && ms > 0 ? Math.floor(ms / 1000) : 0;
  const pad = (n: number) => String(n).padStart(2, '0');
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
}

/**
 * 压缩运行已用秒数(状态栏胶囊 / 压缩过程 / 上下文面板 / 工具卡片的压缩进度共用)。
 * 终态用 startedAt + durationMs 定格,运行中用 now 实时算。
 */
export function compactRunSeconds(
  run: { startedAt: number; finished?: boolean; durationMs?: number },
  nowMs: number
): number {
  if (!run || !run.startedAt) return 0;
  const end = run.finished ? run.startedAt + (run.durationMs || 0) : nowMs;
  return Math.max(0, Math.round((end - run.startedAt) / 1000));
}

/**
 * 一条回复气泡的累计执行耗时(ms)。
 *
 * 口径:已定格的 elapsedMs + 本次请求已运行时间(仅流式中)。中断/继续多次的气泡
 * 靠这个公式把各段时长相加,而不是每次重头计时(那会只剩最后一次请求的时长)。
 * 中断定格、完成落定、关窗兜底、气泡显示都走这一个函数,避免四处分头算。
 *
 * @param msg 只读取耗时相关的三个字段
 * @param now 当前时间戳(测试注入用)
 */
export function replyElapsedMs(
  msg: { elapsedMs?: number; startedAt?: number; streaming?: boolean },
  now = Date.now()
): number {
  const base = msg.elapsedMs ?? 0;
  if (!msg.streaming || !msg.startedAt) return base;
  return base + Math.max(0, now - msg.startedAt);
}
