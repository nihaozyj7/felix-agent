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
import { hidePendingMarks } from './utils/pendingInline';
import { hasVisibleText } from './utils/visibleText';
import { nowTime } from './utils/ids';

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

/** 关闭所有仍打开的思考段(段序自愈)。
 *
 *  think_end 在正常路径上总会到达(正文首增量 / 流结束时闭合,见 agent/stream.go),
 *  但事件流异常、网关提前断连、续写时新旧段交替都可能让它缺席。此时思考段永久停在 open:
 *  气泡最下方那张进行中的思考卡片是 headless 的(刻意不给头部),一旦它不再自动收起,
 *  用户既看不到停止按钮也点不动它——表现就是「工具都在跑了,思考过程却一直挂着收不起来」。
 *  模型是串行输出的:正文段或工具段一开始,前面的思考必定已经结束,按此关掉它是无损的。 */
function closeOpenThinks(model: ReplyStreamModel): ReplyStreamModel {
  let changed = false;
  const segments = model.segments.map((s) => {
    if (s.type !== 'think' || !s.open) return s;
    changed = true;
    return { ...s, open: false };
  });
  return changed ? { ...model, segments } : model;
}

/* ---------- 分批播放视图 ---------- */

/** 播放视图选项 */
export interface PlayViewOptions {
  /** 思考段也按游标截断(平滑播放的逐字揭示)。关掉则思考整段透传(按批的旧节奏):
   *  按批模式下思考游标根本不推进,截断会让思考正文永远是空的。 */
  revealThink?: boolean;
}

/**
 * 从数据段序列构建打字机播放视图:text 段截断到已播字符数(chars=0 的段未轮到,
 * 不显示),播放中段 open=true(展开/光标),播完按数据层闭合状态收尾;
 * 工具段按段序排队——前面还有未播完的 text 时不显示,等正文播完才随段序出现
 * (否则工具行先出现、正文随后插到它上方,工具行被顶下去造成「跳走」重排)。
 *
 * 思考段:按批模式下原样整段透传;平滑模式下(revealThink)同样按游标截断,让思考正文
 * 逐字流入(思考不渲染 markdown,截断只是纯文本切片)。思考段**不参与工具段排队**:
 * 一次长思考(动辄几万字)若挡住后面的正文/工具,表现就是工具调用条已经刷了好几条,
 * 上方正文却迟迟不出来。段序上模型是串行的(思考完才写正文),所以不排队也不会乱序。
 */
export function buildPlayView(
  segments: Seg[],
  cursor: Map<string, number>,
  opts: PlayViewOptions = {}
): Seg[] {
  const showThink = opts.revealThink === true;
  const out: Seg[] = [];
  let pendingText = false; // 前面是否还有未播完/未开播的 text(工具段据此排队)
  for (const s of segments) {
    if (s.type === 'think') {
      if (!showThink) {
        out.push(s);
        continue;
      }
      const len = s.text.length;
      const chars = Math.min(Math.floor(cursor.get(s.id) ?? 0), len);
      const playing = chars < len;
      out.push({ ...s, text: s.text.slice(0, chars), open: playing || s.open });
      continue;
    }
    if (s.type === 'text') {
      const len = s.text.length;
      const chars = Math.min(cursor.get(s.id) ?? 0, len);
      if (chars === 0) {
        // 有内容未播,或段刚开启仍在接收 → 其后的工具段继续排队
        if (len > 0 || s.open) pendingText = true;
        continue;
      }
      const playing = chars < len;
      if (playing) pendingText = true;
      /* 播放中(或段仍在接收)时,末尾未闭合的行内标记符号不显示:
       * 逐字符推进必然会把 `**加粗**` / `代码` / `[链接](url)` 切开,
       * 露出的裸标记比停顿更刺眼(见 utils/pendingInline) */
      const shownText = playing || s.open ? hidePendingMarks(s.text.slice(0, chars)) : s.text.slice(0, chars);
      // 播放中恒 open(光标跟随到播完);播完按数据层状态闭合
      out.push({ ...s, text: shownText, open: playing || s.open });
    } else {
      if (pendingText) continue; // 工具段排队等前面正文播完(严格段序,不插队)
      out.push(s);
    }
  }
  return out;
}

/* ---------- 「正在思考的那一段」判定 ---------- */

/**
 * 从块内数据段与播放视图里挑出「此刻仍在进行的那段思考」;没有则返回 undefined。
 *
 * 判据只有一条:**它是本块数据层里最后到达的那一段**。模型是串行输出的
 * (思考 → 正文 / 工具调用),所以段序里它后面一旦出现正文段或工具段,这段思考
 * 必然已经结束——这与 think_end 事件是否到达无关(事件可能缺席),也不依赖播放进度。
 *
 * 为什么不能只看播放视图的 open:播放视图里的 open = 「数据层仍开着」**或「还在逐字播」**,
 * 而播放游标按设计恒滞后数据末尾(SMOOTH_TAU_MS)。只认 open 时,游标还没追上之前,上一段
 * 思考的卡片就会一直挂在气泡最下方(headless,用户点不掉):此时下一轮请求已经发出、工具条
 * 已经翻到「等待响应」,那张卡片却还显示「思考中」。逐字揭示本身要保留,所以这里只把
 * 「是否还是最新的一段」交给数据层判定,卡片正文仍取播放视图里的截断文本。
 *
 * @param dataSegs 本块的数据层段序列(实时,不等播放进度)
 * @param viewSegs 本块的播放视图段(同 id,文本按播放进度截断)
 */
export function pickLiveThink(
  dataSegs: Seg[],
  viewSegs: Seg[]
): Extract<Seg, { type: 'think' }> | undefined {
  const last = dataSegs[dataSegs.length - 1];
  if (!last || last.type !== 'think') return undefined;
  const shown = viewSegs.find((s): s is Extract<Seg, { type: 'think' }> => s.type === 'think' && s.id === last.id);
  if (!(shown ? shown.open : last.open)) return undefined;
  const seg = shown ?? last;
  /* 思考段在模型吐出第一个 token 之前就已建立(text 为空):此刻不渲染卡片,
   * 否则会先占一块空白区域。空档期的执行态由工具条徽标 / 状态行表达。
   * 判空必须用 hasVisibleText:模型常拿 U+200B 这类不可见字符占位,trim() 判不掉。 */
  return hasVisibleText(seg.text) ? seg : undefined;
}

/** 同一时间可能有多个工具运行，状态行和回到底部按钮都以最后一个活动段为准。 */
export function runningSegment(list: Seg[]): Seg | undefined {
  for (let i = list.length - 1; i >= 0; i--) {
    const s = list[i];
    if (s.type === 'tool' ? s.status === 'running' : s.open) return s;
  }
  return undefined;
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

/* ---------- 事件应用 ---------- */

/** 段 id:事件没带 segId 时按「类型 + 轮次」兜底。
 *  绝不能退化成同一个常量 id(如 "think-?")—— 那样所有缺 id 的事件会被合并进同一个段,
 *  表现就是「整轮输出与思考全塞进一个思考过程」;也不按 seq 兜底,否则一条流会被拆成碎段。 */
function segIdOf(ev: WailsStreamEvent, kind: 'think' | 'text'): string {
  return ev.segId || `${kind}-r${ev.round ?? 0}`;
}

/** 工具段 id:优先取事件 segId(续写时前端给它加了命名空间前缀),退回后端 callId。
 *  绝不能一律用 callId 当段 id——「继续」时后端从 round 0 重新编号,callId
 *  (stream-<round>-<idx>)会与旧请求完全重复,tool_begin/tool_result 便命中旧工具段,
 *  把它的 args/result/status/round 全部覆盖掉(历史工具结果凭空消失,段序也随之错乱)。 */
function toolSegIdOf(ev: WailsStreamEvent): string {
  return ev.segId || ev.callId || '';
}

/** 虚拟工具名(不是模型发起的工具调用,只是过程展示):压缩上下文。
 *  与 Go 端 compactToolName 一致;改动必须两处同步。 */
export const COMPACT_TOOL = 'compact_context';
/** 交付类工具(show_files):它的附件由气泡尾部统一平铺,不算「过程性工具」 */
export const SHOW_FILES_TOOL = 'show_files';

// 验收工具在气泡中可回看，但不是主模型发起的调用，不能参与续写历史。
function isVirtualTool(ev: WailsStreamEvent): boolean {
  return ev.tool === COMPACT_TOOL || ev.tool === 'loop_verify' || !!ev.callId?.startsWith('loop-tool-');
}

export function applyStreamEvent(model: ReplyStreamModel, ev: WailsStreamEvent): ReplyStreamModel {
  if (model.done) return model; // done 后忽略后续事件(防御)
  /* 段序自愈:新思考段 / 正文段 / 工具段一开始,此前仍开着的思考段一律视为结束
   * (理由见 closeOpenThinks)。think_delta 不在此列——它属于正在进行的思考。 */
  if (
    ev.kind === 'think_begin' ||
    ev.kind === 'text_begin' ||
    ev.kind === 'text_delta' ||
    ev.kind === 'tool_begin' ||
    ev.kind === 'tool_result'
  ) {
    model = closeOpenThinks(model);
  }
  switch (ev.kind) {
    case 'think_begin': {
      const segId = segIdOf(ev, 'think');
      if (findSeg(model, segId)) return model; // 幂等
      return appendSeg(model, { type: 'think', id: segId, text: '', open: true, round: ev.round });
    }
    case 'think_delta': {
      const segId = segIdOf(ev, 'think');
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
      const segId = segIdOf(ev, 'think');
      return updateSeg(model, segId, (s) => (s.type === 'think' ? { ...s, open: false } : s));
    }
    case 'text_begin': {
      const segId = segIdOf(ev, 'text');
      if (findSeg(model, segId)) return model; // 幂等
      return appendSeg(model, { type: 'text', id: segId, text: '', open: true, round: ev.round });
    }
    case 'text_delta': {
      const segId = segIdOf(ev, 'text');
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
      const segId = segIdOf(ev, 'text');
      return updateSeg(model, segId, (s) => (s.type === 'text' ? { ...s, open: false } : s));
    }
    case 'tool_begin': {
      const segId = toolSegIdOf(ev);
      const exist = findSeg(model, segId);
      if (exist) {
        // 幂等合并:流中先上报工具名,执行阶段补全 args/label;保留 running 与首次时间
        return updateSeg(model, segId, (s) =>
          s.type === 'tool'
            ? {
                ...s,
                tool: ev.tool || s.tool,
                ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
                ...(ev.args ? { args: ev.args, previewPath: undefined } : {}),
                ...(ev.round !== undefined ? { round: ev.round } : {}),
              }
            : s
        );
      }
      return appendSeg(model, {
        type: 'tool',
        id: segId,
        ...(ev.callId ? { callId: ev.callId } : {}),
        tool: ev.tool || '',
        ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
        ...(ev.args ? { args: ev.args } : {}),
        ...(ev.round !== undefined ? { round: ev.round } : {}),
        ...(isVirtualTool(ev) ? { virtual: true } : {}),
        status: 'running',
        time: nowTime(),
        ts: Date.now(),
      });
    }
    case 'tool_progress': {
      // 路径预览不写入 args / result：续写时仍须区分参数生成中与真正执行中。
      if (ev.previewPath) {
        return updateSeg(model, toolSegIdOf(ev), (s) =>
          s.type === 'tool' && s.status === 'running' && !s.args ? { ...s, previewPath: ev.previewPath } : s
        );
      }
      /* 进度不终结工具段(压缩子 agent 可能跑几分钟):只把「最新在做的事」写进
       * result 与 progress,卡片保持 running。 */
      const segId = toolSegIdOf(ev);
      const progress = {
        phase: ev.compactPhase || '',
        text: ev.result || '',
        done: ev.compactDone || 0,
        total: ev.compactTotal || 0,
      };
      const exist = findSeg(model, segId);
      if (!exist) {
        // 容错:进度先于 tool_begin 到达 → 建段但保持 running
        return appendSeg(model, {
          type: 'tool',
          id: segId,
          ...(ev.callId ? { callId: ev.callId } : {}),
          tool: ev.tool || '',
          ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
          ...(ev.round !== undefined ? { round: ev.round } : {}),
          ...(isVirtualTool(ev) ? { virtual: true } : {}),
          status: 'running',
          result: progress.text,
          progress,
          time: nowTime(),
          ts: Date.now(),
        });
      }
      return updateSeg(model, segId, (s) =>
        s.type === 'tool' ? { ...s, result: progress.text || s.result, progress } : s
      );
    }
    case 'tool_result': {
      const segId = toolSegIdOf(ev);
      const exist = findSeg(model, segId);
      // 工具终态:error 内容区分拒绝/失败;正常即 done
      const status: 'done' | 'error' | 'denied' =
        ev.error
          ? ev.error === '用户拒绝'
            ? 'denied'
            : 'error'
          : 'done';
      const rawResult = ev.error ? ev.error : ev.result || '';
      const resultPath = ev.error ? undefined : cachePathOf(rawResult);
      const resultChars = [...rawResult].length;
      // 气泡里只留前 RESULT_KEEP_CHARS 个字符;完整输出(超过落盘阈值的那些)在 toolcache 里,
      // 由结果卡片上的「查看完整输出」按 resultPath 取回,不再让历史消息整段吞掉正文。
      const result =
        !ev.error && resultChars > RESULT_KEEP_CHARS
          ? [...rawResult].slice(0, RESULT_KEEP_CHARS).join('')
          : rawResult;
      const patch = (s: Seg): Seg => {
        if (s.type !== 'tool') return s;
        const merged = {
          ...s,
          ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
          status,
          result,
          resultChars,
          ...(ev.loopReport ? { loopReport: ev.loopReport } : {}),
          ...(resultPath ? { resultPath } : {}),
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
          id: segId,
          ...(ev.callId ? { callId: ev.callId } : {}),
          tool: ev.tool || '',
          ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
          ...(ev.round !== undefined ? { round: ev.round } : {}),
          ...(isVirtualTool(ev) ? { virtual: true } : {}),
          status,
          result,
          resultChars,
          ...(ev.loopReport ? { loopReport: ev.loopReport } : {}),
          ...(resultPath ? { resultPath } : {}),
          ...(ev.error ? { error: ev.error } : {}),
          ...(ev.attachments && ev.attachments.length ? { attachments: ev.attachments } : {}),
          time: nowTime(),
          ts: Date.now(),
        });
      }
      return updateSeg(model, segId, patch);
    }
    case 'rollback': {
      /* 失败尝试回滚:后端在重试/超限重试/最终失败时列出该次尝试已推送的段 id,
       * 整段移除——失败的半截思考/正文不进入气泡正文、持久化历史与后续上下文。
       * 只按 id 精确删除,之前已完成的工具轮次与用户引导不受影响。 */
      const ids = ev.segIds;
      if (!ids || ids.length === 0) return model;
      const drop = new Set(ids);
      const segments = model.segments.filter((s) => !drop.has(s.id));
      return segments.length === model.segments.length ? model : { ...model, segments };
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
      /* 错误不压进正文段:改由气泡下方的「中断提示条」承载(App 层写 msg.interrupt,
       * MessageItem 渲染)。提示条常驻且带详情/继续,比原来一闪而过的 toast 更有痕迹;
       * 段模型保持「只有真实产出的内容」,复制/编辑/续跑都不会把错误文案当正文。 */
      return {
        ...model,
        done: true,
        error: ev.error,
      };
    default:
      // start / usage / tool_ask / loop_detected / context_compacted:不影响段模型
      return model;
  }
}

/* ---------- 按 seq 排序重放(乱序到达时由上层调用) ---------- */

export function replayEvents(events: WailsStreamEvent[], initialSegments: Seg[] = []): ReplyStreamModel {
  const sorted = [...events].sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0));
  // 「继续」等续写场景已有前序段落:重放只能在它们之上追加,不能从空模型重建
  const base: ReplyStreamModel = { segments: initialSegments.map((s) => ({ ...s })), done: false };
  return sorted.reduce(applyStreamEvent, base);
}

/* ---------- 段序列 → 文本(历史/持久化兼容) ---------- */

/** Loop 验收通过后，只让最后一次提交的答复进入后续对话，保留过程段供回看。 */
function acceptedTextSegments(segs: Seg[]): Seg[] {
  // 验收卡在阶段开始时创建，后续工具段排在卡片之后。
  let end = segs.length - 1;
  while (end >= 0) {
    const s = segs[end];
    if (s.type !== 'tool' || !s.virtual || s.tool === 'loop_verify') break;
    end--;
  }
  const last = segs[end];
  if (last?.type === 'tool' && last.tool === 'loop_verify' && last.status === 'done'
    && last.callId?.endsWith('-review')) {
    for (let i = end - 1; i >= 0; i--) {
      if (segs[i].type === 'text') return [segs[i]];
    }
  }
  return segs;
}

/** 正文文本:所有 text 段拼接(不含思考/工具),发送给模型的历史上下文用 */
export function segmentsToText(segs: Seg[] | undefined): string {
  if (!segs || segs.length === 0) return '';
  return acceptedTextSegments(segs)
    .filter((s): s is Extract<Seg, { type: 'text' }> => s.type === 'text')
    .map((s) => s.text)
    .join('');
}

/** 全文(正文段间 --- 分隔,兼容旧 text 字段) */
export function segmentsToFullText(segs: Seg[] | undefined): string {
  if (!segs || segs.length === 0) return '';
  return acceptedTextSegments(segs)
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
    .filter((s) => s.tool !== SHOW_FILES_TOOL && typeof s.offset === 'number' && s.offset >= 0)
    .sort((a, b) => (a.offset as number) - (b.offset as number));
  const tail = steps.filter(
    (s) => s.tool === SHOW_FILES_TOOL || typeof s.offset !== 'number' || !(s.offset >= 0)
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

/** 工具结果在气泡里保留的字符数(超出部分按 resultPath 查看完整输出) */
const RESULT_KEEP_CHARS = 3000;
/** 后端 previewResult 写进结果正文的落盘路径行前缀(见 toolcache.go) */
const RESULT_PATH_PREFIX = '[结果已保存] ';

/** cachePathOf 从工具结果正文里取出「完整输出」的落盘路径;没有则返回 undefined。 */
function cachePathOf(text: string): string | undefined {
  for (const line of text.split('\n')) {
    if (line.startsWith(RESULT_PATH_PREFIX)) return line.slice(RESULT_PATH_PREFIX.length).trim();
  }
  return undefined;
}
