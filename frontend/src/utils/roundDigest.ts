import type { ChatMessage, Seg } from '../types';
import { condenseConclusion } from './historyCondense';

/**
 * 轮末压缩的输入:把「这一轮干了什么」机械整理成一段文本,交给摘要模型
 * 与旧摘要合并(见 round_compact.go 的 CompactRound)。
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

export interface RoundDigest {
  /** 送进摘要模型的文本 */
  digest: string;
  /** 本轮工具调用次数(0 = 纯问答,Go 侧据此走不调模型的机械追加) */
  toolCalls: number;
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

  return { digest: parts.join('\n\n'), toolCalls: tools.length };
}
