/**
 * 上下文画布:回合切分与 token 估算。
 * 「回合」口径与后端 context.go 的 splitMessageTurns 一致:
 * 一条 user 消息与其后的 AI 消息组成一个画布单元。
 */
import type { ChatMessage } from '../types';
import { segmentsToText } from '../streamModel';

/** 画布回合单元:user 消息 + 其后的 AI 回复(任一可缺省:旧数据可能以 AI 消息开头) */
export interface ContextTurn {
  /** 稳定 key(用于 v-for):以首条消息 id 为准 */
  key: string;
  user?: ChatMessage;
  ai?: ChatMessage;
}

/** 把消息序列切成回合:每条 user 消息开启新回合,后续 AI 消息归入当前回合 */
export function splitTurns(messages: ChatMessage[]): ContextTurn[] {
  const turns: ContextTurn[] = [];
  for (const m of messages) {
    if (m.role === 'user') {
      turns.push({ key: m.id, user: m });
      continue;
    }
    // AI 消息:归入最近回合;回合不存在(旧数据以 AI 开头)时补一个无 user 的回合
    const last = turns[turns.length - 1];
    if (last && !last.ai) {
      last.ai = m;
    } else {
      turns.push({ key: m.id, ai: m });
    }
  }
  return turns;
}

/** 消息参与上下文判定(与 App.vue toHistory 的过滤口径一致) */
export function isInContext(m: ChatMessage): boolean {
  return m.inContext !== false && Boolean(msgText(m));
}

/**
 * 发送起点下标:cutoffMsgId 指向的消息及其之后才进入后续请求,更早的回合被排除。
 * id 失效(消息已删除)或未设置时返回 0(全部发送)。
 */
export function cutoffStart(messages: ChatMessage[], cutoffMsgId?: string): number {
  if (!cutoffMsgId) return 0;
  const i = messages.findIndex((m) => m.id === cutoffMsgId);
  return i < 0 ? 0 : i;
}

/** 消息正文文本(user 纯文本 / AI 段模型正文) */
export function msgText(m: ChatMessage): string {
  return m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
}

/**
 * token 粗估:与 Go 端 agent.estimateTextTokens 同口径
 * (非 ASCII 每字 1 token,ASCII 约 4 字符 1 token)。
 */
export function estimateTextTokens(s: string): number {
  let cjk = 0;
  let ascii = 0;
  for (const ch of s) {
    if (ch.charCodeAt(0) > 0x7f) cjk++;
    else ascii++;
  }
  return cjk + Math.floor(ascii / 4);
}

/** 单条消息的 token 估算(user 计纯文本;AI 计正文文本段 + 被勾选携带的工具往返) */
export function estimateMsgTokens(m: ChatMessage): number {
  let n = estimateTextTokens(msgText(m));
  for (const s of m.segments || []) {
    if (s.type === 'tool' && s.inContext === true) {
      n += estimateTextTokens((s.args || '') + (s.result || '') + (s.error || ''));
    }
  }
  return n;
}

/** token 数格式化(≥1000 显示 K,保留 1 位小数) */
export function fmtTokensShort(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1000) return `${+(n / 1000).toFixed(1)}K`;
  return `${n}`;
}

/** 将发送消息的 token 估算合计(画布顶部占比条用,只算发送起点之后的) */
export function estimateSentTokens(messages: ChatMessage[], cutoffMsgId?: string): number {
  const start = cutoffStart(messages, cutoffMsgId);
  return messages.reduce((sum, m, i) => (i >= start && isInContext(m) ? sum + estimateMsgTokens(m) : sum), 0);
}
