/** 通用 id / 时间工具(对话与消息共用同一个自增序列,避免同毫秒内 id 冲突) */

let seq = 0;

/** 生成唯一 id(`id-<毫秒>-<序号>`) */
export const uid = () => `id-${Date.now()}-${seq++}`;

/** 当前时刻的 HH:MM(对话列表时间显示) */
export function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

/** 截断文本到 n 个字符(超出补省略号) */
export function short(text: string, n: number): string {
  return text.length > n ? text.slice(0, n) + '…' : text;
}
