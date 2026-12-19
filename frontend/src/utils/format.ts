/**
 * 通用显示格式化(全应用唯一口径:别在组件里再写一套)。
 * 同类的 token 单位格式化在 utils/context.ts 的 fmtTokens,时长在 utils/duration.ts。
 */

/** 人类可读的文件大小(附件卡片 / 输入区预览 / 工具条附件行共用) */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0 B';
  if (n < 1024) return `${Math.round(n)} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}

/** 空白折叠成单行(工具参数摘要 / 描述 / 片段预览共用) */
export function oneLine(s: string): string {
  return s.replace(/\s+/g, ' ').trim();
}

/** 错误对象 → 用户可见文本 */
export function errText(e: unknown): string {
  if (typeof e === 'string') return e;
  const m = (e as Error)?.message;
  return m ? m : String(e);
}
