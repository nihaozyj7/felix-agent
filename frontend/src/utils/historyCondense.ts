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
 * 结论的识别不能只看「最后一个 text 段」:模型也可能在单轮里用分隔线把旁白
 * 和结论串成一段。这里把每个 text 段再按分隔线切成块,从后往前跳过过程叙述块。
 */

/** 旧气泡结论正文的保留上限(字符);超出按「首部 70% + 尾部 30%」截断 */
export const HISTORY_CONCLUSION_MAX = 4000;
/** 结论块短于该长度时回补前一个有效块,避免把「以上已完成」当成结论 */
const MIN_CONCLUSION = 80;
/** 超过该长度的块一律视为正文(结论),不再做过程叙述判定 */
const PROCESS_MAX = 300;

/** 分隔线(单独成行的 --- / *** / ___)把同一段正文切成多个工作块 */
const BLOCK_SEP = /\n[ \t]*(?:-{3,}|\*{3,}|_{3,})[ \t]*\n/;

/** 过程旁白的首句特征:「我先读一遍…」「接下来我会…」「测试全绿」 */
const PROCESS_LEAD = new RegExp(
  '^(?:' +
    '我(?:先|来|再|正在|现在|接着|继续|这就|马上|去看|去查|去读|去跑)' +
    '|现在(?:用|去|来|先|看|跑|改|写|补|查|读)' +
    '|先(?:看|读|查|跑|试|改|写|确认|核对|统计|清理|补)' +
    '|接下来|下一步|然后我|接着我|再(?:看|读|查|跑|改|写|补)' +
    '|第[一二三四五六七八九十]步' +
    ')'
);

/** 按分隔线切块(去掉空块) */
const splitBlocks = (text: string): string[] =>
  text
    .split(BLOCK_SEP)
    .map((b) => b.trim())
    .filter(Boolean);

/** 过程旁白判定:短块 + 首句是「我要去做 / 我已经做完某动作」的叙述 */
const looksProcess = (block: string): boolean => {
  if (block.length > PROCESS_MAX) return false;
  const firstLine = (block.split('\n')[0] || '').trim();
  return PROCESS_LEAD.test(firstLine);
};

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

/** 单个 AI 气泡送给模型的历史正文(只保留结论) */
export function condenseConclusion(m: Pick<ChatMessage, 'segments' | 'blocks' | 'text'>): string {
  const textSegs = (m.segments || [])
    .filter((s): s is Extract<Seg, { type: 'text' }> => s.type === 'text' && Boolean(s.text.trim()))
    .map((s) => s.text);
  const blocks: string[] = [];
  for (const t of textSegs) blocks.push(...splitBlocks(t));
  if (!blocks.length) {
    return clampLen(blocksToText((m.blocks || []) as Block[]) || m.text || '');
  }
  // 从后往前找第一个「不是过程旁白」的块;整条都是旁白时回退到最后一块
  let idx = blocks.length - 1;
  while (idx > 0 && looksProcess(blocks[idx])) idx--;
  let out = blocks[idx];
  if (out.length < MIN_CONCLUSION && idx > 0) {
    // 末块极短(「以上已完成」之类):回补前一个有效块
    let prev = idx - 1;
    while (prev > 0 && looksProcess(blocks[prev])) prev--;
    out = blocks[prev] + '\n\n' + out;
  }
  return clampLen(out);
}
