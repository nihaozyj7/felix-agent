import type { ChatMessage, Seg } from '../types';
import type { WailsChatMessage } from '../wails.d';
import { condenseConclusion } from './historyCondense';

/**
 * 轮末压缩的输入:把「这一轮干了什么」机械整理成一段文本,交给摘要子 agent
 * (见 round_compact.go 的 CompactRound 与 summary_agent.go)。
 *
 * 为什么不让模型直接读本轮全文:正文里绝大部分是过程旁白与工具输出,
 * 送进去既贵又会被摘要模型复述;而「读了哪些文件、跑了哪些命令、写到哪里、
 * 结论是什么」是能从前端段模型里**直接读出来**的事实,不需要模型理解。
 * 输入降到几百字,摘要质量反而更稳。
 */

/** 用户需求 / 助手结论各自的保留上限(字符) */
export const ROUND_DIGEST_TEXT_MAX = 4000;
/** 单条工具调用的参数展示上限 */
export const ROUND_DIGEST_ARG_MAX = 160;
/** 摘要输入里最多列出的工具调用条数(几十轮工具循环时不能无限膨胀) */
export const ROUND_DIGEST_TOOL_MAX = 60;

/** 更早未压缩历史的拼接上限(字符) */
export const ROUND_GAP_MAX = 8000;

export interface RoundDigest {
  /** 送进摘要子 agent 的文本 */
  digest: string;
}

/**
 * 把「上一份摘要之后、本轮之前」的未压缩历史拼成一段文本,交给摘要子 agent 一并吸纳。
 *
 * 为什么必须这么做:前端写回的是「已覆盖条数 = 当前全部历史」,而后端按这个条数
 * 直接丢掉前面的原文(见 agent.BuildAgentMessages)。只要中间存在「摘要没吸纳、
 * 却被条数一跳跳过」的区间,那段原文就永久消失。会产生这种区间的两条路径:
 *   - 上一轮轮末压缩失败(上游超时/空返回/超硬上限),那一轮的原文留在历史里;
 *   - 「继续」续写不新增消息条数,续出来的正文同样落在被跳过的区间里。
 *
 * 返回 null 表示这段历史太长、拼不下:调用方应放弃本轮压缩(宁可多花 token
 * 也不能跳着丢内容),而不是截断后照旧前移覆盖条数。
 */
export function buildGapDigest(msgs: WailsChatMessage[]): string | null {
  if (!msgs.length) return '';
  const lines = msgs.map((m) => {
    const who = m.role === 'user' ? '[用户]' : '[助手]';
    return `${who} ${m.content}`.trim();
  });
  const text =
    '【更早的未压缩历史(尚未进摘要,需与已有摘要一并纳入,勿丢失其中的结论与待办)】\n' + lines.join('\n\n');
  if ([...text].length > ROUND_GAP_MAX) return null;
  return text;
}

const clamp = (text: string, max: number): string => {
  const chars = [...text];
  return chars.length <= max ? text : chars.slice(0, max).join('') + '…';
};

/** 工具段 → 一行「工具名: 参数摘要 [状态]」 */
const toolLine = (t: Extract<Seg, { type: 'tool' }>): string => {
  const args = (t.args || '').replace(/\s+/g, ' ').trim();
  const status = t.status === 'done' ? 'ok' : t.status;
  return `- ${t.tool}${args ? ': ' + clamp(args, ROUND_DIGEST_ARG_MAX) : ''} [${status}]`;
};

/** 组装本轮摘要输入:用户需求(原文) + 工具调用清单 + 助手结论 */
export function buildRoundDigest(
  userText: string,
  ai: Pick<ChatMessage, 'segments' | 'blocks' | 'text'>
): RoundDigest {
  const tools = (ai.segments || []).filter((s): s is Extract<Seg, { type: 'tool' }> => s.type === 'tool');
  const shown = tools.slice(0, ROUND_DIGEST_TOOL_MAX);
  const parts: string[] = [];

  const ask = userText.trim();
  if (ask) parts.push('【本轮用户需求】\n' + clamp(ask, ROUND_DIGEST_TEXT_MAX));

  if (tools.length) {
    const lines = shown.map(toolLine);
    if (tools.length > shown.length) lines.push(`- (其余 ${tools.length - shown.length} 条省略)`);
    parts.push(`【本轮工具调用】共 ${tools.length} 次\n` + lines.join('\n'));
  } else {
    parts.push('【本轮工具调用】无(纯问答轮次)');
  }

  const conclusion = condenseConclusion(ai).trim();
  if (conclusion) parts.push('【本轮助手结论】\n' + clamp(conclusion, ROUND_DIGEST_TEXT_MAX));

  return { digest: parts.join('\n\n') };
}
