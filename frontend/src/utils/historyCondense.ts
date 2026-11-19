import type { Block, ChatMessage, Seg } from '../types';
import { blocksToText } from './markdown';

/**
 * 历史正文瘦身:旧气泡只把「结论」交给模型。
 *
 * 一个气泡里可能有几十段正文——「我先读一遍现有文档」「现在用脚本逐处改写」
 * 「替换已全部完成」这类阶段性旁白是当时的工作过程,对下一次对话没有价值;
 * 留在上下文里反而会让模型继续模仿「叙述代替执行」的模式(把该调工具的动作
 * 写进正文,一个工具都不调),长循环里还会自我强化。旁白本身对用户是有信息
 * 量的(能看到在做什么),所以只在这一层过滤,气泡展示不变。
 *
 * 结论的判定刻意保持最简:取最后一个非空 text 段。上下文管理这一层不需要严格
 * ——即便偶尔混进一段过程叙述,也比把整条回复的全部过程都塞进去好得多;反过来
 * 用启发式去「识别旁白」的收益很小,却容易误杀真结论(例如结论自身就带分隔线,
 * 或末段是「已编译完成」这类完成态措辞)。
 */

/** 旧气泡结论正文的保留上限(字符);超出按「首部 70% + 尾部 30%」截断 */
export const HISTORY_CONCLUSION_MAX = 4000;

/** 超长结论按首部 70% + 尾部 30% 截断(保留开头论点与结尾收束) */
const clampLen = (text: string): string => {
  const chars = [...text];
  if (chars.length <= HISTORY_CONCLUSION_MAX) return text;
  const head = Math.floor(HISTORY_CONCLUSION_MAX * 0.7);
  const tail = HISTORY_CONCLUSION_MAX - head;
  return (
    chars.slice(0, head).join('') +
    `\n\n…(此处省略 ${chars.length - head - tail} 字)…\n\n` +
    chars.slice(chars.length - tail).join('')
  );
};

/** 单个 AI 气泡送给模型的历史正文(只保留最后一个 text 段) */
export function condenseConclusion(m: Pick<ChatMessage, 'segments' | 'blocks' | 'text'>): string {
  const textSegs = (m.segments || [])
    .filter((s): s is Extract<Seg, { type: 'text' }> => s.type === 'text' && Boolean(s.text.trim()))
    .map((s) => s.text.trim());
  if (textSegs.length) return clampLen(textSegs[textSegs.length - 1]);
  // 段模型缺失的旧气泡:退回 blocks / 纯文本
  return clampLen((blocksToText((m.blocks || []) as Block[]) || m.text || '').trim());
}
