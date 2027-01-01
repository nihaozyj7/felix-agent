/** 通用 id / 时间工具(对话与消息共用同一个自增序列,避免同毫秒内 id 冲突) */

let seq = 0;

/** 生成唯一 id(`<前缀>-<毫秒>-<序号>`);前缀区分用途(对话/消息默认 id,发送队列 queue) */
export const uid = (prefix = 'id') => `${prefix}-${Date.now()}-${seq++}`;

/** 当前时刻的 HH:MM(对话列表时间显示) */
export function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

/** 对话快照里的「最后活动时刻」`YYYY-MM-DD HH:MM`(后端 ConvSnapshot.Time 同口径)。
 *  必须按**对话自己的最后活动时刻**生成,不能用写盘瞬间:后端快照的 Time 会被
 *  LoadConversation 回填成历史栏时间,而每次启动前端都会把所有对话各保存一次
 *  (加载完都换了对象引用),写 now 就等于每次开机把全部对话时间刷成同一时刻。 */
export function snapshotStamp(ms?: number): string {
  if (!ms || !Number.isFinite(ms)) return '';
  const d = new Date(ms);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** 截断文本到 n 个字符(超出补省略号) */
export function short(text: string, n: number): string {
  return text.length > n ? text.slice(0, n) + '…' : text;
}
