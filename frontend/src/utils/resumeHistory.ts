import type { ChatMessage, Seg } from '../types';
import type { WailsChatMessage } from '../wails.d';
import { COMPACT_TOOL } from '../streamModel';

/** 被中断但已开始执行的工具:合成结果告诉模型「结果未知,先核实实际状态」 */
export const INTERRUPTED_TOOL_RESULT =
  '工具执行被中断，结果未知，可能已执行；先核实实际状态，避免重复执行有副作用的操作。';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

/** 工具段是否已拿到确定结果(原样携带,模型据此不会重复执行) */
const hasResult = (s: ToolSeg): boolean =>
  s.status === 'done' || s.status === 'error' || s.status === 'denied';

/** 已进入执行阶段但被中断(args 非空 → 执行期 tool_begin 已下发,可能已部分执行) */
const startedButInterrupted = (s: ToolSeg): boolean =>
  (s.status === 'interrupted' || s.status === 'running') && !!(s.args && s.args.trim());

/** 虚拟工具段:不是模型发起的调用(压缩上下文的过程卡片、Loop 验收),永不回传模型。
 * 除显式 virtual 标记外,再按工具名/调用 id 兜底旧数据(与 streamModel.isVirtualTool 同口径)。 */
const isVirtual = (s: ToolSeg): boolean =>
  !!s.virtual ||
  s.tool === COMPACT_TOOL ||
  s.tool === 'loop_verify' ||
  !!s.callId?.startsWith('loop-tool-') ||
  s.id.includes('loop-tool-');

/**
 * 把一条被中断的 AI 气泡里「已完成/已开始的工具轮次」物化成模型消息(「继续」续跑用)。
 *
 * AI 气泡可以包含几十上百轮工具调用,中断只发生在最后一轮请求(模型调用失败/
 * 用户停止/超限),此前各轮的工具调用早已执行完毕、结果确定。继续时应把这些往返原样
 * 交给模型,只重发最后一轮请求,而不是把整个气泡丢掉重来——已完成工具的结果原样
 * 带回,模型据此不会重复执行它们(长任务的「第 100 轮异常不丢前 99 轮」)。
 *
 * 工具段的取舍:
 * - done / error / denied:已拿到确定结果,原样携带调用与结果;
 * - interrupted / running 且已有完整参数(args 非空,说明已进入执行阶段):以一条
 *   「被中断、结果未知」的合成结果携带,让模型知道这次调用没有结果、需先核实状态,
 *   而不是完全不知道自己调用过它;
 * - 只有流式占位(无 args,还没开始执行,例如模型刚吐出工具名就断流/被停止)或
 *   失败尝试的残段:丢弃,由模型重新生成;
 * - 虚拟工具段(压缩上下文的过程卡片、验收)与思考段不是模型发起的调用,一律跳过。
 *
 * 失败那一轮的半截正文由后端 rollback 事件从段序列里移除(不会进到 segments);
 * 这里再兜底:没有可携带工具的轮次不输出(其半截正文自然也不进历史)。
 */
export function resumeHistory(m: ChatMessage): WailsChatMessage[] {
  const groups = new Map<number, { texts: string[]; tools: ToolSeg[] }>();
  for (const s of m.segments || []) {
    if (s.type === 'think') continue;
    const r = s.round ?? 0;
    const g = groups.get(r) || { texts: [], tools: [] };
    if (s.type === 'text') g.texts.push(s.text);
    // 虚拟工具段(压缩上下文的过程卡片等)不是模型发起的调用,物化成 tool_calls
    // 会把不存在的工具名发给模型(上游直接报错),一律跳过
    else if (!isVirtual(s) && (hasResult(s) || startedButInterrupted(s))) g.tools.push(s);
    groups.set(r, g);
  }
  const out: WailsChatMessage[] = [];
  for (const r of [...groups.keys()].sort((a, b) => a - b)) {
    const g = groups.get(r)!;
    if (!g.tools.length) continue; // 没有可携带的工具调用 → 该轮不携带
    /* 调用 id 用「段 id + 轮次」:同一气泡多次续写时段的 callId(stream-<round>-<idx>)
     * 会重复出现,直接沿用会造出重复的 tool_call_id(tool_calls 与 tool 消息靠它配对) */
    const ids = g.tools.map((t) => `${t.id}#r${r}`);
    out.push({
      role: 'assistant',
      content: g.texts.join('\n\n').trim(),
      toolCalls: g.tools.map((t, i) => ({
        id: ids[i],
        type: 'function',
        function: { name: t.tool, arguments: t.args && t.args.trim() ? t.args : '{}' },
      })),
    });
    g.tools.forEach((t, i) => {
      out.push({
        role: 'tool',
        toolCallId: ids[i],
        content: hasResult(t)
          ? t.status === 'done'
            ? t.result || '(空结果)'
            : t.error || '工具执行失败'
          : INTERRUPTED_TOOL_RESULT,
      });
    });
  }
  return out;
}
