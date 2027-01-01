const common = [
  '正在处理你的请求', '开始忙活了', '正在专心工作', '已经开始动手了',
];
const rare = [
  '撸起了袖子', '开始转动小齿轮了', '进入了心流状态',
];

/** 用消息 ID 稳定抽取,虚拟滚动重挂载也不换句,无需在消息中保存。 */
export function workHint(messageId: string): string {
  let hash = 2166136261;
  for (const ch of messageId) hash = Math.imul(hash ^ ch.charCodeAt(0), 16777619) >>> 0;
  const pool = hash % 10 === 0 ? rare : common;
  return `Felix ${pool[Math.floor(hash / 10) % pool.length]}…`;
}
