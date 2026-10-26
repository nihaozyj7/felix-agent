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

/** 保留 digits 位小数并去掉多余的 0(12.0 → 12,1.50 → 1.5) */
function trimZero(n: number, digits: number): string {
  return String(Number(n.toFixed(digits)));
}
