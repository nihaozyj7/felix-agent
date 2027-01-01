const common = [
  '正在工作', '开始忙活了', '正在处理中', '已经开始行动了',
  '干劲满满', '撸起了袖子', '进入了工作状态', '正在大显身手',
  '的小齿轮转起来了', '正在施展魔法', '决定先干再说', '二话不说就开干了',
  '正在全神贯注地工作', '进入了心流状态', '正在默默努力', '正在认真捣鼓着什么',
];
const rare = [
  '燃起来了', '正在偷偷加班', '的 CPU 开始发热了',
  '选择用行动证明自己', '已进入忘我境界', '表示这题我会',
];

/** 用消息 ID 稳定抽取,虚拟滚动重挂载也不换句,无需在消息中保存。 */
export function workHint(messageId: string): string {
  let hash = 2166136261;
  for (const ch of messageId) hash = Math.imul(hash ^ ch.charCodeAt(0), 16777619) >>> 0;
  const pool = hash % 10 === 0 ? rare : common;
  return `Felix ${pool[Math.floor(hash / 10) % pool.length]}…`;
}
