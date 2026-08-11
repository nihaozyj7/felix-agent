/**
 * 数据驱动的消息段模型(streamModel)
 *
 * 设计原则:数据与界面两套,彻底解耦。
 *  - 数据层:Go 端推送的 chat:stream 事件是 append-only 事件日志,每条带全局
 *    seq(单调递增)。事件到达即应用(reducer),不阻塞、多块收多快;乱序到达
 *    时由上层按 seq 排序后重放(本模块的 reducer 对乱序/丢事件幂等容错)。
 *  - 界面层:一条 AI 回复 = 有序段序列 segments(think / text / tool),渲染器
 *    按段序顺序输出,工具位置由段序决定,不再依赖文本字符锚点。
 *
 * 容错策略(数据本身可能乱序/缺失,界面必须自愈):
 *  - think_delta/text_delta 先于 begin 到达 → 容错创建段(增量归入新段);
 *  - tool_result 先于 tool_begin 到达 → 容错创建段并直接落终态;
 *  - 同 id 的 begin 重复到达 → 幂等忽略;tool_begin 重复到达 → 合并补全参数,
 *    保留 running 状态与首次时间(流中先上报工具名,执行阶段补全 args)。
 */
import type { Attachment, Seg } from './types';
import type { WailsStreamEvent } from './wails.d';

/** 一条回复的流式模型(done 后不可再变) */
export interface ReplyStreamModel {
  segments: Seg[];
  done: boolean;
  error?: string;
}

export function emptyStreamModel(): ReplyStreamModel {
  return { segments: [], done: false };
}

/* ---------- 段查找与更新 ---------- */

function findSeg(model: ReplyStreamModel, id: string): Seg | undefined {
  return model.segments.find((s) => s.id === id);
}

/** 更新指定段(不存在则返回原模型;存在则替换,保持其余段不变) */
function updateSeg(model: ReplyStreamModel, id: string, upd: (s: Seg) => Seg): ReplyStreamModel {
  let changed = false;
  const segments = model.segments.map((s) => {
    if (s.id !== id) return s;
    changed = true;
    return upd(s);
  });
  return changed ? { ...model, segments } : model;
}

function appendSeg(model: ReplyStreamModel, seg: Seg): ReplyStreamModel {
  return { ...model, segments: [...model.segments, seg] };
}

/* ---------- 打字机播放视图 ---------- */

/**
 * 从数据段序列构建打字机播放视图:think/text 段截断到已播字符数(chars=0 的段
 * 未轮到,不显示),播放中段 open=true(展开/光标),播完段 open=false(闭合/折叠);
 * 工具段等它前面所有 think/text 段播完才显示(排队,不抢跑)。
 * 严格段序由「第一个未播完段」驱动,播放顺序与段序列一致。
 */
export function buildPlayView(segments: Seg[], cursor: Map<string, number>): Seg[] {
  const out: Seg[] = [];
  let beforeDone = true; // 前面所有 think/text 段是否已播完
  for (const s of segments) {
    if (s.type === 'think' || s.type === 'text') {
      const len = s.text.length;
      const chars = Math.min(cursor.get(s.id) ?? 0, len);
      /* 段仍在流式接收(think_end/text_end 未到,数据层 open=true)时,即使播放
       * 已追上当前文本也视为"未完成":保持展开且后续段继续排队——避免模型
       * 思考停顿/网络卡顿时已显示内容播完即折叠、新增量到达又展开的闪烁 */
      if (chars < len || s.open) beforeDone = false; // 未播完(含未轮到)或仍在接收
      if (chars === 0) continue; // 未轮到,不显示
      const playing = chars < len;
      out.push({ ...s, text: s.text.slice(0, chars), open: playing || s.open });
    } else if (beforeDone) {
      out.push(s); // 工具段:前面段已播完才显示
    }
  }
  return out;
}

/* ---------- 停止/收尾 ---------- */

/** 闭合所有仍打开的段(用户停止时无 done 事件,前端手动收尾) */
export function closeStreamModel(model: ReplyStreamModel): ReplyStreamModel {
  return {
    ...model,
    done: true,
    segments: model.segments.map((s) => {
      if (s.type === 'think' || s.type === 'text') return { ...s, open: false };
      if (s.type === 'tool' && s.status === 'running') return { ...s, status: 'interrupted' as const };
      return s;
    }),
  };
}

/** 消息段模型 → 前端消息字段(AI 消息流式更新用) */
export function segmentsToMsgFields(model: ReplyStreamModel): {
  segments: Seg[];
  streaming: boolean;
} {
  return { segments: model.segments, streaming: !model.done };
}

/* ---------- 事件应用 ---------- */

export function applyStreamEvent(model: ReplyStreamModel, ev: WailsStreamEvent): ReplyStreamModel {
  if (model.done) return model; // done 后忽略后续事件(防御)
  switch (ev.kind) {
    case 'think_begin': {
      const segId = ev.segId || 'think-?';
      if (findSeg(model, segId)) return model; // 幂等
      return appendSeg(model, { type: 'think', id: segId, text: '', open: true, round: ev.round });
    }
    case 'think_delta': {
      const segId = ev.segId || 'think-?';
      const delta = ev.delta || '';
      const exist = findSeg(model, segId);
      // 容错:delta 先于 begin 到达 → 创建段
      if (!exist) {
        return appendSeg(model, { type: 'think', id: segId, text: delta, open: true, round: ev.round });
      }
      return updateSeg(model, segId, (s) =>
        s.type === 'think' ? { ...s, text: s.text + delta } : s
      );
    }
    case 'think_end': {
      const segId = ev.segId || 'think-?';
      return updateSeg(model, segId, (s) => (s.type === 'think' ? { ...s, open: false } : s));
    }
    case 'text_begin': {
      const segId = ev.segId || 'text-?';
      if (findSeg(model, segId)) return model; // 幂等
      return appendSeg(model, { type: 'text', id: segId, text: '', open: true, round: ev.round });
    }
    case 'text_delta': {
      const segId = ev.segId || 'text-?';
      const delta = ev.delta || '';
      const exist = findSeg(model, segId);
      if (!exist) {
        return appendSeg(model, { type: 'text', id: segId, text: delta, open: true, round: ev.round });
      }
      return updateSeg(model, segId, (s) =>
        s.type === 'text' ? { ...s, text: s.text + delta } : s
      );
    }
    case 'text_end': {
      const segId = ev.segId || 'text-?';
      return updateSeg(model, segId, (s) => (s.type === 'text' ? { ...s, open: false } : s));
    }
    case 'tool_begin': {
      const callId = ev.callId || '';
      const exist = findSeg(model, callId);
      if (exist) {
        // 幂等合并:流中先上报工具名,执行阶段补全 args/label;保留 running 与首次时间
        return updateSeg(model, callId, (s) =>
          s.type === 'tool'
            ? {
                ...s,
                tool: ev.tool || s.tool,
                ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
                ...(ev.args ? { args: ev.args } : {}),
                ...(ev.round !== undefined ? { round: ev.round } : {}),
              }
            : s
        );
      }
      return appendSeg(model, {
        type: 'tool',
        id: callId,
        tool: ev.tool || '',
        ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
        ...(ev.args ? { args: ev.args } : {}),
        ...(ev.round !== undefined ? { round: ev.round } : {}),
        status: 'running',
        time: nowTime(),
        ts: Date.now(),
      });
    }
    case 'tool_result': {
      const callId = ev.callId || '';
      const exist = findSeg(model, callId);
      // 工具终态:error 内容区分拒绝/失败;正常即 done
      const status: 'done' | 'error' | 'denied' =
        ev.error
          ? ev.error === '用户拒绝'
            ? 'denied'
            : 'error'
          : 'done';
      const result = ev.error ? ev.error : (ev.result || '').slice(0, 3000);
      const patch = (s: Seg): Seg => {
        if (s.type !== 'tool') return s;
        const merged = {
          ...s,
          status,
          result,
          ...(ev.error ? { error: ev.error } : {}),
          ...(ev.attachments && ev.attachments.length ? { attachments: ev.attachments } : {}),
        } as Seg;
        // 终态时以首次起始时间戳补算调用用时
        if (merged.type === 'tool' && merged.durMs === undefined && typeof merged.ts === 'number') {
          merged.durMs = Math.max(0, Date.now() - merged.ts);
        }
        return merged;
      };
      if (!exist) {
        // 容错:result 先于 begin 到达 → 直接落终态
        return appendSeg(model, {
          type: 'tool',
          id: callId,
          tool: ev.tool || '',
          ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
          ...(ev.round !== undefined ? { round: ev.round } : {}),
          status,
          result,
          ...(ev.error ? { error: ev.error } : {}),
          ...(ev.attachments && ev.attachments.length ? { attachments: ev.attachments } : {}),
          time: nowTime(),
          ts: Date.now(),
        });
      }
      return updateSeg(model, callId, patch);
    }
    case 'done':
      // 收尾:闭合所有仍打开的段
      return {
        ...model,
        done: true,
        segments: model.segments.map((s) =>
          s.type === 'think' || s.type === 'text' ? { ...s, open: false } : s
        ),
      };
    case 'error':
      return { ...model, done: true, error: ev.error };
    default:
      // start / usage / tool_ask / loop_detected / context_compacted:不影响段模型
      return model;
  }
}

/* ---------- 按 seq 排序重放(乱序到达时由上层调用) ---------- */

export function replayEvents(events: WailsStreamEvent[]): ReplyStreamModel {
  const sorted = [...events].sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0));
  return sorted.reduce(applyStreamEvent, emptyStreamModel());
}

/* ---------- 段序列 → 文本(历史/持久化兼容) ---------- */

/** 正文文本:所有 text 段拼接(不含思考/工具),发送给模型的历史上下文用 */
export function segmentsToText(segs: Seg[] | undefined): string {
  if (!segs || segs.length === 0) return '';
  return segs
    .filter((s): s is Extract<Seg, { type: 'text' }> => s.type === 'text')
    .map((s) => s.text)
    .join('');
}

/** 全文(正文段间 --- 分隔,兼容旧 text 字段) */
export function segmentsToFullText(segs: Seg[] | undefined): string {
  if (!segs || segs.length === 0) return '';
  return segs
    .filter((s): s is Extract<Seg, { type: 'text' }> => s.type === 'text')
    .map((s) => s.text)
    .join('\n\n---\n\n');
}

/** 全部思考文本(兼容旧 think 字段) */
export function segmentsToThink(segs: Seg[] | undefined): string {
  if (!segs || segs.length === 0) return '';
  return segs
    .filter((s): s is Extract<Seg, { type: 'think' }> => s.type === 'think')
    .map((s) => s.text)
    .join('');
}

/* ---------- 旧数据兼容:legacy 消息(text/think/steps)→ 段序列 ---------- */

/**
 * 把旧结构消息(text / think / steps 三字段)转换为段序列,渲染层统一走段模型。
 * 工具段顺序:有 offset 锚点的按 offset 排序插入正文之间;无锚点的排正文末尾;
 * show_files 展示类工具排在最后(附件卡片)。
 */
export function legacyToSegments(msg: {
  text?: string;
  think?: string;
  steps?: Array<{
    id: string;
    tool: string;
    label?: string;
    args?: string;
    result?: string;
    error?: string;
    status: string;
    time?: string;
    ts?: number;
    durMs?: number;
    offset?: number;
    attachments?: Attachment[];
  }>;
}): Seg[] {
  const segs: Seg[] = [];
  if (msg.think) {
    segs.push({ type: 'think', id: 'think-legacy', text: msg.think, open: false });
  }
  const text = msg.text || '';
  const steps = msg.steps || [];
  if (steps.length === 0) {
    if (text) segs.push({ type: 'text', id: 'text-legacy', text, open: false });
    return segs;
  }
  // 普通工具按 offset 升序;show_files 展示类最后
  const anchored = steps
    .filter((s) => s.tool !== 'show_files' && typeof s.offset === 'number' && s.offset >= 0)
    .sort((a, b) => (a.offset as number) - (b.offset as number));
  const tail = steps.filter(
    (s) => s.tool === 'show_files' || typeof s.offset !== 'number' || !(s.offset >= 0)
  );
  let last = 0;
  for (const st of anchored) {
    const off = Math.min(Math.max(0, st.offset as number), text.length);
    if (off < last) continue;
    if (off > last) {
      segs.push({ type: 'text', id: 'text-legacy', text: text.slice(last, off), open: false });
    }
    segs.push(toToolSeg(st));
    last = off;
  }
  if (last < text.length) {
    segs.push({ type: 'text', id: 'text-legacy', text: text.slice(last), open: false });
  }
  for (const st of tail) segs.push(toToolSeg(st));
  return segs;
}

function toToolSeg(st: {
  id: string;
  tool: string;
  label?: string;
  args?: string;
  result?: string;
  error?: string;
  status: string;
  time?: string;
  ts?: number;
  durMs?: number;
  attachments?: Attachment[];
}): Seg {
  const status = (['running', 'done', 'error', 'denied', 'interrupted'] as const).includes(
    st.status as never
  )
    ? (st.status as 'running' | 'done' | 'error' | 'denied' | 'interrupted')
    : 'done';
  return {
    type: 'tool',
    id: st.id,
    tool: st.tool,
    ...(st.label ? { label: st.label } : {}),
    ...(st.args ? { args: st.args } : {}),
    ...(st.result ? { result: st.result } : {}),
    ...(st.error ? { error: st.error } : {}),
    ...(st.time ? { time: st.time } : {}),
    ...(typeof st.ts === 'number' ? { ts: st.ts } : {}),
    ...(typeof st.durMs === 'number' ? { durMs: st.durMs } : {}),
    ...(st.attachments && st.attachments.length ? { attachments: st.attachments } : {}),
    status,
  };
}

/* ---------- 工具 ---------- */

function nowTime(): string {
  const d = new Date();
  const p = (n: number) => String(n).padStart(2, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** 工具段类型守卫 */
export function isToolSeg(s: Seg): s is Extract<Seg, { type: 'tool' }> {
  return s.type === 'tool';
}

/* ---------- 轮次分组(工具调用按 round 聚合显示) ---------- */

/** 一轮的内容组:同一 round 的连续段(思考/正文/工具),按段序保持 */
export interface RoundGroup {
  /** 轮次号(旧数据无 round 字段统一归 0) */
  round: number;
  segs: Seg[];
  /** 本轮参与折叠条统计的工具段(排除 show_files 展示类) */
  tools: Array<Extract<Seg, { type: 'tool' }>>;
}

/**
 * 把段序列按 round 边界聚合成轮次组:同 round 且连续的段归一组,
 * round 变化即切新组(一轮的思考/正文/工具在段序中连续,故边界即轮次)。
 * 旧数据(段无 round)统一归入 round 0。
 */
export function groupSegsByRound(segs: Seg[]): RoundGroup[] {
  const groups: RoundGroup[] = [];
  for (const s of segs) {
    const r = s.round ?? 0;
    const last = groups[groups.length - 1];
    if (last && last.round === r) {
      last.segs.push(s);
      if (s.type === 'tool' && s.tool !== 'show_files') last.tools.push(s);
    } else {
      groups.push({
        round: r,
        segs: [s],
        tools: s.type === 'tool' && s.tool !== 'show_files' ? [s] : [],
      });
    }
  }
  return groups;
}
