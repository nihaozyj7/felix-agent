import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import type { AgentStep, Attachment, AttachmentBatch, Block, ChatMessage, PathInspect, ReplyStats } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { renderInline } from '../utils/inline';
import type { PathState } from '../utils/inline';
import { copyText } from '../utils/clipboard';
import { toolLabel } from '../utils/toolNames';
import { stripToolTokens, TOOL_TOKEN, TOOL_TOKEN_END } from '../utils/toolTokens';
import { CodeBlock } from './CodeBlock';
import { HtmlPreview } from './HtmlPreview';
import { TextPreview, isTextFile } from './TextPreview';
import { Portal } from './Portal';
import {
  ArrowDownIcon,
  CheckIcon,
  CloseIcon,
  CopyIcon,
  EditIcon,
  ForkIcon,
  LogoIcon,
  RefreshIcon,
  TrashIcon,
  UserIcon,
} from './icons';

/* ============ 内容块渲染 ============ */
function BlockView({
  block,
  pk,
  streaming,
  cursorAtEnd,
  stepById,
  onToolClick,
  onOpenPath,
  pathState,
}: {
  block: Block;
  pk: string;
  streaming: boolean;
  /** 是否为最后一个块:流式时在其最后一行文本末尾追加光标 */
  cursorAtEnd: boolean;
  /** 工具步骤映射(callId → step),用于把内联工具条锚点替换为组件 */
  stepById: Map<string, AgentStep>;
  /** 点击内联工具条打开详情 */
  onToolClick: (id: string) => void;
  /** 点击路径/本地链接时打开(气泡路径点击) */
  onOpenPath: (path: string) => void;
  /** 路径验证状态(存在才显示为链接);不传则路径按普通文本渲染 */
  pathState?: PathState;
}) {
  const cursor = cursorAtEnd ? <span className="stream-cursor" /> : null;
  switch (block.type) {
    case 'p':
      return (
        <p className="md-block">
          {renderSegments(block.text, { pk, stepById, onToolClick, onOpenPath, cursor, pathState })}
        </p>
      );
    case 'h1':
      return (
        <h1 className="md-block">
          {renderSegments(block.text, { pk, stepById, onToolClick, onOpenPath, cursor, pathState })}
        </h1>
      );
    case 'h2':
      return (
        <h2 className="md-block">
          {renderSegments(block.text, { pk, stepById, onToolClick, onOpenPath, cursor, pathState })}
        </h2>
      );
    case 'h3':
      return (
        <h3 className="md-block">
          {renderSegments(block.text, { pk, stepById, onToolClick, onOpenPath, cursor, pathState })}
        </h3>
      );
    case 'h4':
      return (
        <h4 className="md-block">
          {renderSegments(block.text, { pk, stepById, onToolClick, onOpenPath, cursor, pathState })}
        </h4>
      );
    case 'hr':
      return <hr className="md-block" />;
    case 'ul':
      return (
        <ul className="md-block">
          {block.items.map((it, i) => (
            <li key={i}>
              {renderSegments(it, {
                pk: `${pk}-li${i}`,
                stepById,
                onToolClick,
                onOpenPath,
                pathState,
                cursor: cursorAtEnd && i === block.items.length - 1 ? cursor : null,
              })}
            </li>
          ))}
        </ul>
      );
    case 'quote':
      return (
        <blockquote className="md-block">
          {block.text.split('\n').map((line, i) => (
            <span key={i}>
              {renderSegments(line, {
                pk: `${pk}-q${i}`,
                stepById,
                onToolClick,
                onOpenPath,
                pathState,
                cursor: cursorAtEnd && i === block.text.split('\n').length - 1 ? cursor : null,
              })}
              {i < block.text.split('\n').length - 1 && <br />}
            </span>
          ))}
        </blockquote>
      );
    case 'code':
      /* 代码块内不内联插入工具条(会破坏代码),占位符清理为空白 */
      return (
        <div className="md-block">
          <CodeBlock code={stripToolTokens(block.text)} lang={block.lang} streaming={streaming} />
        </div>
      );
    case 'table':
      return (
        <div className="md-block">
          <table className="md-table">
            <thead>
              <tr>
                {block.headers.map((h, hi) => (
                  <th key={hi}>{renderSegments(h, { pk: `${pk}-th${hi}`, stepById, onToolClick, onOpenPath, pathState })}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((r, ri) => (
                <tr key={ri}>
                  {r.map((c, ci) => (
                    <td key={ci}>{renderSegments(c, { pk: `${pk}-td${ri}-${ci}`, stepById, onToolClick, onOpenPath, pathState })}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    default:
      return null;
  }
}

/* ============ 思考过程(灰色文字,无方框;完成后折叠) ============ */
function Thinking({ text, streaming }: { text: string; streaming: boolean }) {
  /* 流式中展开,完成后自动折叠;用户可手动点击标题栏切换 */
  const [open, setOpen] = useState(streaming);
  const bodyRef = useRef<HTMLDivElement>(null);
  const lines = useMemo(() => text.split('\n'), [text]);

  useEffect(() => {
    setOpen(streaming);
  }, [streaming]);

  /* 流式中内容区自动滚动到底部 */
  useEffect(() => {
    if (streaming && bodyRef.current) {
      bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
    }
  }, [text, streaming]);

  return (
    <details className={`think-bubble ${streaming ? 'streaming' : ''}`} open={open}>
      <summary
        className="think-bubble-head"
        title={open ? '收起思考过程' : '展开思考过程'}
        onClick={(e) => {
          e.preventDefault();
          setOpen((o) => !o);
        }}
      >
        思考过程
      </summary>
      <div className="think-bubble-body" ref={bodyRef}>
        {lines.map((line, i) => (
          <span key={i} className="think-line">
            {line}
            {streaming && i === lines.length - 1 && <span className="stream-cursor" />}
            {i < lines.length - 1 && <br />}
          </span>
        ))}
      </div>
    </details>
  );
}

/* ============ 用量指标(气泡外,时间戳行右侧) ============ */
function StatsLine({ stats, totalChars }: { stats: ReplyStats; totalChars: number }) {
  const totalCache = stats.cacheHitTokens + stats.cacheMissTokens;
  const dtSec = stats.totalMs / 1000;
  return (
    <span className="msg-stats">
      <span className="stat-in">↑</span>{stats.promptTokens} tok
      <span className="stat-sep"> · </span>
      <span className="stat-out">↓</span>{stats.completionTokens} tok
      {totalCache > 0 && (
        <>
          <span className="stat-sep"> · </span>
          <span>缓存 {Math.round((stats.cacheHitTokens / totalCache) * 100)}%</span>
        </>
      )}
      {/* 速度 = (思考文字 + 正文文字) ÷ 总时长(请求开始到结束,含思考时间) */}
      {totalChars > 0 && dtSec > 0 && (
        <>
          <span className="stat-sep"> · </span>
          <span>{(totalChars / dtSec).toFixed(1)} t/s</span>
        </>
      )}
      {/* 回复耗时:从用户发送消息到消息结束 */}
      <span className="stat-sep"> · </span>
      <span>耗时 {dtSec.toFixed(1)}s</span>
    </span>
  );
}

/* ============ 工具调用步骤(agent 模式:内联跟随正文,点击弹出层展开) ============ */
function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

/* ---- 工具条内联锚点:在 markdown 源文本中插入占位符,渲染时替换为内联工具条 ----
 * 占位符常量与清理函数统一在 utils/toolTokens.ts,markdown 解析器(utils/markdown.ts)
 * 与渲染层共用同一份定义。 */

/** 把工具步骤按 offset 锚点插入正文文本(多个同位置步骤连续占位,渲染时合并为一组)。
 * show_files 属于展示类工具:它的「调用」不显示为内联工具条,附件卡片直接插在调用处正文流中,
 * 因此不生成占位符,只把锚点位置记录到 attachAnchors(step id → 展示文本中的字符偏移)。
 * 流式渐进渲染期间 msg.text 短于已接收正文,offset 会被 clamp 到渲染末尾——
 * 这是预期行为:工具条先贴住「当前已渲染正文」的尾部,渲染追平后自然落回锚点。 */
function buildDisplayText(
  text: string,
  steps: AgentStep[]
): { text: string; attachAnchors: Map<string, number> } {
  const attachAnchors = new Map<string, number>();
  if (!steps || steps.length === 0) return { text: text || '', attachAnchors };
  const anchored = steps
    .filter((s) => typeof s.offset === 'number' && s.offset >= 0)
    .sort((a, b) => (a.offset as number) - (b.offset as number));
  let out = '';
  let last = 0;
  for (const s of anchored) {
    const off = Math.min(Math.max(0, s.offset as number), text.length);
    if (off < last) continue; // 防御:重复锚点已插入
    out += text.slice(last, off);
    if (s.tool === 'show_files') {
      /* 展示类:记录正文位置,不插占位符(其调用不在工具条中显示) */
      attachAnchors.set(s.id, out.length);
    } else {
      out += TOOL_TOKEN + s.id + TOOL_TOKEN_END;
    }
    last = off;
  }
  out += text.slice(last);
  /* 无锚点 / 锚点非法(负值、NaN)的旧数据:普通工具兜底追加(正文末尾,内联不换行);
   * show_files 记录为正文末尾位置(附件排最后) */
  const tail = steps.filter((s) => typeof s.offset !== 'number' || !(s.offset >= 0));
  for (const s of tail) {
    if (s.tool === 'show_files') {
      attachAnchors.set(s.id, out.length);
    } else {
      out += TOOL_TOKEN + s.id + TOOL_TOKEN_END;
    }
  }
  return { text: out, attachAnchors };
}

/** 把含占位符的文本切分为「文本段 / 工具 id 段」交替序列 */
function splitByToolTokens(text: string): { kind: 'text' | 'tool'; value: string }[] {
  const out: { kind: 'text' | 'tool'; value: string }[] = [];
  let idx = 0;
  while (true) {
    const s = text.indexOf(TOOL_TOKEN, idx);
    if (s < 0) {
      if (idx < text.length) out.push({ kind: 'text', value: text.slice(idx) });
      break;
    }
    const e = text.indexOf(TOOL_TOKEN_END, s + TOOL_TOKEN.length);
    if (e < 0) {
      if (idx < text.length) out.push({ kind: 'text', value: text.slice(idx) });
      break;
    }
    if (s > idx) out.push({ kind: 'text', value: text.slice(idx, s) });
    out.push({ kind: 'tool', value: text.slice(s + TOOL_TOKEN.length, e) });
    idx = e + 1;
  }
  return out;
}

/** 清理占位符(代码块等不宜内联插入的场景)——由 utils/toolTokens.ts 提供 */

/** 渲染文本段:普通文本走 renderInline,占位符替换为内联工具条(连续占位符合并为一组) */
function renderSegments(
  text: string,
  opts: {
    pk: string;
    stepById: Map<string, AgentStep>;
    onToolClick: (id: string) => void;
    onOpenPath: (path: string) => void;
    cursor?: ReactNode;
    pathState?: PathState;
  }
): ReactNode[] {
  const { pk, stepById, onToolClick, onOpenPath, cursor, pathState } = opts;
  const parts: ReactNode[] = [];
  let ri = 0;
  let ti = 0;
  let toolRun: AgentStep[] = [];
  const flushTool = () => {
    if (toolRun.length > 0) {
      const group = toolRun;
      toolRun = [];
      parts.push(
        <ToolStepsInline key={`${pk}-t${ti++}`} steps={group} onOpen={onToolClick} />
      );
    }
  };
  for (const seg of splitByToolTokens(text)) {
    if (seg.kind === 'text') {
      if (seg.value) {
        flushTool();
        parts.push(...renderInline(seg.value, `${pk}-r${ri++}`, onOpenPath, pathState));
      }
    } else {
      const st = stepById.get(seg.value);
      if (st) toolRun.push(st);
    }
  }
  flushTool();
  if (cursor) parts.push(cursor);
  return parts;
}

/** 解析工具参数 JSON(失败返回空对象) */
function stepArgs(s: AgentStep): Record<string, unknown> {
  try {
    const v = JSON.parse(s.args || '{}');
    return v && typeof v === 'object' ? (v as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

/** 统计字符串 / 字符串数组 / 替换片段数组({old,new})的字符总数;不适用返回 null */
function countChars(v: unknown): number | null {
  if (typeof v === 'string') return v.length;
  if (Array.isArray(v)) {
    let n = 0;
    let any = false;
    for (const it of v) {
      if (typeof it === 'string') {
        n += it.length;
        any = true;
      } else if (it && typeof it === 'object') {
        const o = it as Record<string, unknown>;
        if (typeof o.old === 'string') {
          n += o.old.length;
          any = true;
        }
        if (typeof o.new === 'string') {
          n += o.new.length;
          any = true;
        }
      }
    }
    return any ? n : null;
  }
  return null;
}

/** 取路径的末段文件名/目录名(超长截断) */
function pathBase(v: unknown): string {
  if (typeof v !== 'string' || !v) return '';
  const i = Math.max(v.lastIndexOf('/'), v.lastIndexOf('\\'));
  const base = i >= 0 ? v.slice(i + 1) : v;
  return base.length > 24 ? base.slice(0, 24) + '…' : base;
}

/** 工具条的展示文本:名称 + 括号内「参数摘要 / 动态计时」。
 * 摘要示例:写入文件(65字)、替换内容(↓56,↑580)、读取文件(app.ts)、
 * 执行命令(6s)。执行中计时随 ticker 每秒刷新,任务卡死时数字也会跳动,
 * 用户可据此判断工具仍在推进而非假死。 */
function toolBadge(s: AgentStep): { name: string; arg: string; dur: string | null } {
  const name = s.label || toolLabel(s.tool);
  const a = stepArgs(s);
  let arg = '';
  switch (s.tool) {
    case 'write_file': {
      const c = a.content;
      if (typeof c === 'string') arg = `${c.length}字`;
      break;
    }
    case 'replace_in_file': {
      const oldL = countChars(a.old);
      const newL = countChars(a.new);
      const parts: string[] = [];
      if (oldL !== null) parts.push(`↓${oldL}`);
      if (newL !== null) parts.push(`↑${newL}`);
      arg = parts.join(',');
      break;
    }
    case 'read_file': {
      const b = pathBase(a.path);
      if (b) arg = b;
      break;
    }
    case 'list_dir': {
      const b = pathBase(a.path);
      if (b) arg = b;
      break;
    }
    case 'grep': {
      if (typeof a.pattern === 'string' && a.pattern) {
        arg = a.pattern.length > 16 ? a.pattern.slice(0, 16) + '…' : a.pattern;
      }
      break;
    }
  }
  /* 计时:执行中动态显示(随 ticker 刷新);完成且 ≥1s 显示固定用时,避免噪音 */
  let dur: string | null = null;
  if (s.status === 'running') {
    if (typeof s.ts === 'number') {
      const ms = Math.max(0, Date.now() - s.ts);
      dur = ms < 1000 ? '<1s' : `${Math.round(ms / 1000)}s`;
    }
  } else if (s.status === 'done' && typeof s.durMs === 'number' && s.durMs >= 1000) {
    dur = `${Math.round(s.durMs / 1000)}s`;
  }
  return { name, arg, dur };
}

/** 内联工具条:跟随在正文文本流中,不单独占行;点击打开详情并定位到该工具。
 * 点击具体工具标签 → 详情定位并展开该工具;点击条的其他空白处 → 定位到第一个。
 * 全部步骤完成(成功)时整体显示绿色;运行中/失败/已拒绝各有状态样式。
 * memo + areEqual(引用比较):renderSegments 每次渲染都会新建 steps 数组,
 * 但元素来自 stepById(引用随 msg.steps 稳定),流式输出期间父级每帧重渲染
 * 时元素引用不变 → 跳过工具条重渲染;步骤数据真正变化(addStep/updateStep
 * 创建新对象)或执行中计时 ticker(内部 setState)时才刷新。 */
const ToolStepsInline = memo(
  function ToolStepsInline({
    steps,
    onOpen,
  }: {
    steps: AgentStep[];
    onOpen: (id: string) => void;
  }) {
    const running = steps.some((s) => s.status === 'running');
    const failed = steps.some((s) => s.status === 'error');
    const denied = steps.some((s) => s.status === 'denied');
    const done = !running && !failed && !denied;
    /* 执行中每秒刷新:让计时数字持续跳动,用户可实时观察任务是否仍在推进 */
    const [, setTick] = useState(0);
    useEffect(() => {
      if (!running) return;
      const t = window.setInterval(() => setTick((x) => x + 1), 500);
      return () => window.clearInterval(t);
    }, [running]);
    return (
      <span
        className={`tool-steps-inline${running ? ' running' : ''}${failed ? ' failed' : ''}${denied ? ' denied' : ''}${done ? ' done' : ''}`}
        onClick={() => onOpen(steps[0]?.id)}
        title={running ? '工具执行中,点击查看详情' : '工具调用,点击查看详情'}
      >
        {steps.map((s, i) => {
          const b = toolBadge(s);
          return (
            <span key={s.id}>
              {i > 0 && <span className="tool-sep"> → </span>}
              <span
                className={`tool-label ${
                  s.status === 'running' ? 'tool-running' : s.status === 'error' ? 'tool-failed' : s.status === 'denied' ? 'tool-denied' : ''
                }`}
                onClick={(e) => {
                  e.stopPropagation();
                  onOpen(s.id);
                }}
                title={s.status === 'running' ? '工具执行中,点击查看详情' : '点击查看该工具详情'}
              >
                {b.name}
                {(b.arg || b.dur) && (
                  <span className="tool-badge">
                    (
                    <span className="tool-badge-inner">
                      {b.arg && <span className="tool-badge-arg">{b.arg}</span>}
                      {b.arg && b.dur && <span className="tool-badge-sep">,</span>}
                      {b.dur && <span className={`tool-badge-dur${running ? ' live' : ''}`}>{b.dur}</span>}
                    </span>
                    )
                  </span>
                )}
              </span>
            </span>
          );
        })}
        {running && <span className="tool-steps-inline-state">…</span>}
      </span>
    );
  },
  /* 引用比较:steps 数组本身每次新建,但元素来自 stepById 且引用稳定;
   * onOpen 已由父级 useCallback 稳定化,引用相等即可 */
  (prev, next) =>
    prev.onOpen === next.onOpen &&
    prev.steps.length === next.steps.length &&
    prev.steps.every((s, i) => s === next.steps[i])
);

/** 工具调用用时格式化 */
function fmtDur(s: AgentStep): string {
  if (typeof s.durMs !== 'number') return '—';
  return s.durMs < 1000 ? `${s.durMs} ms` : `${(s.durMs / 1000).toFixed(1)} s`;
}

/** 工具调用详情弹出层:纵向时间线。
 * 每个项目展示:工具名称 / 起始时间 / 调用用时,以及单行「工具输入」「工具输出」摘要;
 * 点击项目展开完整输入输出与附件。
 * focusId:打开时定位(滚动)到该工具并自动展开,只滚动对话框内部列表,不带动外层聊天滚动。 */
function ToolStepsDialog({ steps, focusId, onClose }: { steps: AgentStep[]; focusId?: string | null; onClose: () => void }) {
  const nameOf = (s: AgentStep) => s.label || toolLabel(s.tool);
  const [openId, setOpenId] = useState<string | null>(focusId ?? null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const itemRefs = useRef<Map<string, HTMLElement>>(new Map());
  /* 挂载时把当前点击的工具滚动到列表可视区(顶部留一点间距) */
  useEffect(() => {
    if (!focusId || !bodyRef.current) return;
    const el = itemRefs.current.get(focusId);
    const box = bodyRef.current;
    if (!el || !box) return;
    const elRect = el.getBoundingClientRect();
    const boxRect = box.getBoundingClientRect();
    box.scrollTop = box.scrollTop + elRect.top - boxRect.top - 12;
  }, [focusId]);
  /* 多行内容压成一行摘要 */
  const oneLine = (t?: string) => (t || '').replace(/\s+/g, ' ').trim();
  const stateText = (s: AgentStep) =>
    s.status === 'running' ? '运行中…' : s.status === 'done' ? '完成' : s.status === 'denied' ? '已拒绝' : '失败';
  return (
    <Portal>
      <div className="overlay" onClick={onClose}>
        <div className="dialog toolsteps-dialog" onClick={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <span className="toolask-title">工具调用详情</span>
          <button className="icon-btn" aria-label="关闭" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body toolsteps-list scroll" ref={bodyRef}>
          <ol className="tool-timeline">
            {steps.map((s) => {
              const open = openId === s.id;
              const showArgs = !!s.args && s.args !== '{}';
              const showResult = !!s.result;
              return (
                <li
                  key={s.id}
                  ref={(el) => {
                    if (el) itemRefs.current.set(s.id, el);
                    else itemRefs.current.delete(s.id);
                  }}
                  className={`tl-item ${s.status}${open ? ' open' : ''}`}
                >
                  <span className={`tl-dot ${s.status}`} />
                  <div
                    className="tl-card"
                    onClick={() => setOpenId(open ? null : s.id)}
                    title={open ? '收起详情' : '点击查看完整输入输出'}
                  >
                    <div className="tl-head">
                      <span className="tl-name">{nameOf(s)}</span>
                      <span className="tl-time">起始 {s.time || '—'}</span>
                      <span className="tl-dur">用时 {fmtDur(s)}</span>
                      <span className={`tl-state ${s.status}`}>{stateText(s)}</span>
                    </div>
                    {open ? (
                      /* 展开区点击不触发卡片收起(避免查看/选择内容时误操作) */
                      <div className="tl-detail" onClick={(e) => e.stopPropagation()}>
                        {showArgs && (
                          <>
                            <div className="tl-detail-label">工具输入</div>
                            <pre className="tool-step-args">{s.args}</pre>
                          </>
                        )}
                        {showResult && (
                          <>
                            <div className="tl-detail-label">工具输出</div>
                            <pre className="tool-step-result">{s.result}</pre>
                          </>
                        )}
                        {s.attachments && s.attachments.length > 0 && (
                          <>
                            <div className="tl-detail-label">附件</div>
                            <div className="tool-step-files">
                              {s.attachments.map((a) => (
                                <span key={a.path} className="tool-step-file" title={a.path}>
                                  📎 {a.name} ({fmtSize(a.size)})
                                </span>
                              ))}
                            </div>
                          </>
                        )}
                      </div>
                    ) : (
                      <>
                        {showArgs && (
                          <div className="tl-row">
                            <span className="tl-row-label">输入</span>
                            <span className="tl-row-text">{oneLine(s.args)}</span>
                          </div>
                        )}
                        {showResult && (
                          <div className="tl-row">
                            <span className="tl-row-label">输出</span>
                            <span className="tl-row-text">{oneLine(s.result)}</span>
                          </div>
                        )}
                        {!showArgs && !showResult && (
                          <div className="tl-row empty">
                            {s.status === 'running' ? '正在执行…' : '无输入输出'}
                          </div>
                        )}
                      </>
                    )}
                  </div>
                </li>
              );
            })}
          </ol>
        </div>
      </div>
      </div>
    </Portal>
  );
}

/* ============ 展示附件(气泡末尾:一批文件一张大卡片,可另存整个文件夹) ============ */
function Attachments({
  batches,
  onSave,
  onRead,
  onReadInlineHtml,
  onSaveFolder,
}: {
  batches: AttachmentBatch[];
  onSave: (path: string) => void;
  onRead: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
}) {
  const [preview, setPreview] = useState<{ name: string; html?: string; url?: string } | null>(null);
  const [textPreview, setTextPreview] = useState<{ name: string; path: string } | null>(null);
  const [busy, setBusy] = useState(false);
  if (batches.length === 0) return null;
  const isHtml = (name: string) => /\.html?$/i.test(name);

  const openPreview = async (a: Attachment) => {
    if (busy) return;
    setBusy(true);
    try {
      // 优先内联预览(Go 端已把相对 css/js/图片内联进文档),失败退回原文
      const html = await onReadInlineHtml(a.path);
      if (html !== null) {
        setPreview({ name: a.name, html });
        return;
      }
      const plain = await onRead(a.path);
      if (plain !== null) setPreview({ name: a.name, html: plain });
    } finally {
      setBusy(false);
    }
  };

  /* 单个附件行(文件卡片内的文件条目,带预览/另存操作) */
  const renderFileRow = (a: Attachment) => (
    <div key={a.path} className="attach-file-row" title={a.path}>
      <span className="attach-file-name">📄 {a.name}</span>
      <span className="attach-file-size">{fmtSize(a.size)}</span>
      <div className="attach-file-ops">
        {isHtml(a.name) && (
          <button className="btn-outline small" disabled={busy} onClick={() => void openPreview(a)}>
            运行并预览
          </button>
        )}
        {!isHtml(a.name) && isTextFile(a.name) && (
          <button className="btn-outline small" disabled={busy} onClick={() => setTextPreview({ name: a.name, path: a.path })}>
            预览
          </button>
        )}
        <button className="btn-outline small" onClick={() => onSave(a.path)}>
          另存为
        </button>
      </div>
    </div>
  );

  return (
    <>
      <div className="msg-attachments">
        {batches.map((b, bi) =>
          b.files.length === 1 ? (
            /* 单文件:只展示这一个文件本身,不提供文件夹形式的展示/整文件夹另存 */
            <div key={bi} className="attach-group-card attach-single">
              {b.intro && <div className="attach-single-intro">{b.intro}</div>}
              {renderFileRow(b.files[0])}
            </div>
          ) : (
            /* 多文件:以文件夹分组卡片展示,提供整体另存为文件夹 */
            <div key={bi} className="attach-group-card">
              <div className="attach-group-head">
                <span className="attach-group-title">📁 {b.group || '文件'}</span>
                {b.intro && <span className="attach-group-intro">{b.intro}</span>}
              </div>
              <div className="attach-group-files">{b.files.map((a) => renderFileRow(a))}</div>
              <div className="attach-group-foot">
                <div className="spacer"></div>
                <span className="attach-group-count">{b.files.length} 个文件</span>
                <button
                  className="btn-outline small"
                  onClick={() => onSaveFolder(b.group, b.files.map((f) => f.path))}
                >
                  💾 另存为整个文件夹
                </button>
              </div>
            </div>
          )
        )}
      </div>
      {preview && (
        <HtmlPreview title={`HTML 预览 · ${preview.name}`} html={preview.html} onClose={() => setPreview(null)} />
      )}
      {textPreview && (
        <TextPreview
          title={textPreview.name}
          path={textPreview.path}
          onRead={onRead}
          onClose={() => setTextPreview(null)}
        />
      )}
    </>
  );
}

/* ============ 消息操作按钮 ============ */
function ActButton({
  title,
  danger,
  onClick,
  children,
}: {
  title: string;
  danger?: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      className={`msg-act ${danger ? 'danger' : ''}`}
      title={title}
      aria-label={title}
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
    >
      {children}
    </button>
  );
}

/* ============ 单条消息(memo 化:流式更新只重渲染目标消息) ============ */
interface MessageItemProps {
  convId: string;
  msg: ChatMessage;
  onSaveAttachment: (path: string) => void;
  onReadAttachment: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  onEditMsg: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  onOpenPath: (path: string) => void;
  /** 路径验证状态(存在才显示为链接);由 MessageList 维护,验证通过后重渲染 */
  pathState?: PathState;
  /** 路径验证完成计数:递增触发 memo 失效重渲染(把已确认路径从纯文本变链接) */
  pathTick: number;
}

const MessageItem = memo(function MessageItem({
  convId,
  msg,
  onSaveAttachment,
  onReadAttachment,
  onReadInlineHtml,
  onSaveFolder,
  onRegenerate,
  onFork,
  onEditMsg,
  onDeleteMsg,
  onReanswer,
  onOpenPath,
  pathState,
  pathTick,
}: MessageItemProps) {
  /* 工具步骤映射:callId → step(内联工具条锚点替换用) */
  const stepById = useMemo<Map<string, AgentStep>>(
    () => new Map((msg.steps || []).map((s) => [s.id, s])),
    [msg.steps]
  );

  /* blocks 依赖 text + steps 缓存:工具步骤锚点先插入占位符再解析 markdown,
   * 避免流式更新时反复解析全文;锚点随正文增长保持稳定位置。
   * show_files 的「调用」不进锚点流(不显示为工具条),其附件锚点单独记录。 */
  const { text: displayText, attachAnchors } = useMemo(
    () => buildDisplayText(msg.text || '', msg.steps || []),
    [msg.text, msg.steps]
  );
  const blocks = useMemo<Block[]>(
    () => (displayText ? markdownToBlocks(displayText) : msg.blocks || []),
    [displayText, msg.blocks]
  );

  /* 内联工具条点击 → 详情弹出层:记录当前点击的工具 id,打开时定位到它。
   * useCallback 稳定引用:ToolStepsInline 是 memo 组件,引用不稳定会让 memo 失效,
   * 流式输出期间父级每帧重渲染时工具条也跟着重渲染。 */
  const [toolOpen, setToolOpen] = useState(false);
  const [toolFocusId, setToolFocusId] = useState<string | null>(null);
  const handleToolClick = useCallback((id: string) => {
    setToolFocusId(id);
    setToolOpen(true);
  }, []);

  /* 展示附件批次:一次 show_files 调用 = 一批(共享 group/intro),按锚点定位到
   * 工具调用处的正文流;无锚点(旧数据)记 MAX 排末尾 */
  const attachBatches = useMemo<{ key: string; pos: number; batch: AttachmentBatch }[]>(() => {
    const list = (msg.steps || [])
      .filter((s) => s.tool === 'show_files' && s.attachments && s.attachments.length > 0)
      .map((s) => ({
        key: s.id,
        pos: attachAnchors.get(s.id) ?? Number.MAX_SAFE_INTEGER,
        batch: {
          group: (s.attachments || [])[0]?.group || '',
          intro: (s.attachments || [])[0]?.intro || '',
          files: s.attachments || [],
        },
      }));
    return list.sort((a, b) => a.pos - b.pos);
  }, [msg.steps, attachAnchors]);

  /* 渲染序列:正文块与附件批次按位置归并——附件插到「第一个 start 大于其锚点」的块之前,
   * 即紧跟工具调用时刻的正文之后;剩余(无锚点/正文末尾)追加到末尾 */
  const renderList = useMemo<
    ({ kind: 'block'; block: Block } | { kind: 'attach'; batch: AttachmentBatch; key: string })[]
  >(() => {
    const out: ({ kind: 'block'; block: Block } | { kind: 'attach'; batch: AttachmentBatch; key: string })[] = [];
    let bi = 0;
    for (const b of blocks) {
      const bStart = b.start ?? 0;
      /* <= :锚点恰落在某块行首(上一段换行后立刻调用工具)时也插到该块前 */
      while (bi < attachBatches.length && attachBatches[bi].pos <= bStart) {
        out.push({ kind: 'attach', batch: attachBatches[bi].batch, key: attachBatches[bi].key });
        bi++;
      }
      out.push({ kind: 'block', block: b });
    }
    while (bi < attachBatches.length) {
      out.push({ kind: 'attach', batch: attachBatches[bi].batch, key: attachBatches[bi].key });
      bi++;
    }
    return out;
  }, [blocks, attachBatches]);

  /* 最后一个正文块的索引(流式光标只追加在正文末尾,附件之后不追加) */
  const lastBlockIndex = useMemo(() => {
    for (let k = renderList.length - 1; k >= 0; k--) {
      if (renderList[k].kind === 'block') return k;
    }
    return -1;
  }, [renderList]);

  const [copied, setCopied] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');

  const handleCopy = () => {
    copyText(msg.text || '')
      .then(() => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      })
      .catch(() => undefined);
  };

  const startEdit = () => {
    setDraft(msg.text || '');
    setEditing(true);
  };
  const saveEdit = () => {
    onEditMsg(convId, msg.id, draft);
    setEditing(false);
  };

  if (msg.role === 'user') {
    return (
      <div className="msg user" id={`msg-${msg.id}`}>
        <div className="avatar me">
          <UserIcon />
        </div>
        <div className="msg-body">
          <div className="bubble user">{msg.text}</div>
          <div className="msg-meta">
            <span className="msg-time">{msg.time}</span>
            <div className="msg-actions">
              <ActButton title={copied ? '已复制' : '复制'} onClick={handleCopy}>
                {copied ? <CheckIcon /> : <CopyIcon />}
              </ActButton>
              <ActButton title="删除" danger onClick={() => onDeleteMsg(convId, msg.id)}>
                <TrashIcon />
              </ActButton>
              <ActButton title="重新回答" onClick={() => onReanswer(convId, msg.id)}>
                <RefreshIcon />
              </ActButton>
            </div>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="msg" id={`msg-${msg.id}`}>
      <div className="avatar ai">
        <LogoIcon />
      </div>
      <div className="msg-body">
        <div className={`bubble ai ${msg.streaming ? 'streaming' : ''}`}>
          {editing ? (
            <>
              <textarea
                className="msg-edit"
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                spellCheck={false}
              />
              <div className="msg-edit-actions">
                <button className="btn-ghost" onClick={() => setEditing(false)}>
                  取消
                </button>
                <button className="btn-solid" onClick={saveEdit}>
                  保存
                </button>
              </div>
            </>
          ) : (
            <>
              {msg.think ? <Thinking text={msg.think} streaming={!!msg.streaming && !msg.thinkDone} /> : null}
              {renderList.map((it, i) =>
                it.kind === 'block' ? (
                  <BlockView
                    key={i}
                    block={it.block}
                    pk={`m${i}`}
                    streaming={!!msg.streaming}
                    cursorAtEnd={!!msg.streaming && (msg.text?.length ?? 0) > 0 && i === lastBlockIndex}
                    stepById={stepById}
                    onToolClick={handleToolClick}
                    onOpenPath={onOpenPath}
                    pathState={pathState}
                  />
                ) : (
                  /* 展示附件:插在工具调用处的正文流中(show_files 调用本身不显示工具条) */
                  <Attachments
                    key={it.key}
                    batches={[it.batch]}
                    onSave={onSaveAttachment}
                    onRead={onReadAttachment}
                    onReadInlineHtml={onReadInlineHtml}
                    onSaveFolder={onSaveFolder}
                  />
                )
              )}
              {toolOpen && msg.steps && msg.steps.length > 0 && (
                <ToolStepsDialog steps={msg.steps} focusId={toolFocusId} onClose={() => setToolOpen(false)} />
              )}
            </>
          )}
        </div>
        <div className="msg-meta">
          <span className="msg-time">喵 ~ · {msg.time}</span>
          <div className="msg-actions">
            <ActButton title={copied ? '已复制' : '复制'} onClick={handleCopy}>
              {copied ? <CheckIcon /> : <CopyIcon />}
            </ActButton>
            <ActButton title="重新生成" onClick={() => onRegenerate(convId, msg.id)}>
              <RefreshIcon />
            </ActButton>
            <ActButton title="分叉到新对话" onClick={() => onFork(convId, msg.id)}>
              <ForkIcon />
            </ActButton>
            <ActButton title="编辑" onClick={startEdit}>
              <EditIcon />
            </ActButton>
            <ActButton title="删除" danger onClick={() => onDeleteMsg(convId, msg.id)}>
              <TrashIcon />
            </ActButton>
          </div>
          <span className="msg-meta-spacer"></span>
          {!msg.streaming && msg.stats && (
            <StatsLine stats={msg.stats} totalChars={(msg.text?.length || 0) + (msg.think?.length || 0)} />
          )}
        </div>
      </div>
    </div>
  );
});

/* ============ 空状态 ============ */
function EmptyState({ onChip }: { onChip: (q: string) => void }) {
  return (
    <div className="empty">
      <div className="empty-icon">
        <LogoIcon width={24} height={24} />
      </div>
      <div className="empty-title">开始一段新的对话</div>
      <div className="empty-desc">和喵喵助手聊聊你的想法与灵感,或粘贴一段文字让它帮你润色。</div>
    </div>
  );
}

/* ============ 消息列表 ============ */
interface MessageListProps {
  convId: string;
  messages: ChatMessage[];
  onChip: (q: string) => void;
  onSaveAttachment: (path: string) => void;
  onReadAttachment: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  onEditMsg: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  onOpenPath: (path: string) => void;
}

export function MessageList({
  convId,
  messages,
  onChip,
  onSaveAttachment,
  onReadAttachment,
  onReadInlineHtml,
  onSaveFolder,
  onRegenerate,
  onFork,
  onEditMsg,
  onDeleteMsg,
  onReanswer,
  onOpenPath,
}: MessageListProps) {
  const ref = useRef<HTMLDivElement>(null);

  /* 回调稳定化(性能关键):父组件(App)每次渲染都会重建全部回调引用,若直接透传,
   * MessageItem 的 memo 会因回调 props 变化而全部失效——流式输出期间 App 每帧
   * setChat 重渲染,导致所有历史消息每帧全量重渲染,是主要卡顿来源。
   * 这里用 ref 保存最新回调,对外只暴露空依赖的稳定包装(调用时始终走最新实现,
   * 行为与直接透传完全一致),让非目标消息的 memo 生效。 */
  const cbRef = useRef({
    onChip,
    onSaveAttachment,
    onReadAttachment,
    onReadInlineHtml,
    onSaveFolder,
    onRegenerate,
    onFork,
    onEditMsg,
    onDeleteMsg,
    onReanswer,
    onOpenPath,
  });
  cbRef.current = {
    onChip,
    onSaveAttachment,
    onReadAttachment,
    onReadInlineHtml,
    onSaveFolder,
    onRegenerate,
    onFork,
    onEditMsg,
    onDeleteMsg,
    onReanswer,
    onOpenPath,
  };
  const stable = useMemo(
    () => ({
      onChip: (q: string) => cbRef.current.onChip(q),
      onSaveAttachment: (p: string) => cbRef.current.onSaveAttachment(p),
      onReadAttachment: (p: string) => cbRef.current.onReadAttachment(p),
      onReadInlineHtml: (p: string) => cbRef.current.onReadInlineHtml(p),
      onSaveFolder: (g: string, ps: string[]) => cbRef.current.onSaveFolder(g, ps),
      onRegenerate: (c: string, m: string) => cbRef.current.onRegenerate(c, m),
      onFork: (c: string, m: string) => cbRef.current.onFork(c, m),
      onEditMsg: (c: string, m: string, t: string) => cbRef.current.onEditMsg(c, m, t),
      onDeleteMsg: (c: string, m: string) => cbRef.current.onDeleteMsg(c, m),
      onReanswer: (c: string, m: string) => cbRef.current.onReanswer(c, m),
      onOpenPath: (p: string) => cbRef.current.onOpenPath(p),
    }),
    []
  );

  /* 路径验证(气泡内路径识别):
   *  - 候选路径先显示为普通文本,后台调 ResolvePath 验证(绝对路径查存在性,
   *    ./ 与文件名在对话工作区内匹配)
   *  - 验证通过(exists)才渲染为可点击链接,点击用解析后的绝对路径
   *  - 缓存结果避免重复验证;pathState 引用稳定,不破坏 MessageItem 的 memo */
  const [pathVerified, setPathVerified] = useState(0);
  const pathCacheRef = useRef<Map<string, PathInspect>>(new Map());
  const pathPendingRef = useRef<Set<string>>(new Set());
  const pathTimerRef = useRef<number | null>(null);
  /* 当前对话(用于切换后丢弃过期验证结果) */
  const prevConvRef2 = useRef(convId);
  const pathState = useMemo<PathState>(
    () => ({
      get: (token: string) => pathCacheRef.current.get(token),
      request: (token: string) => {
        /* 已验证(含确认不存在)不再重复请求 */
        if (pathCacheRef.current.has(token) || pathPendingRef.current.has(token)) return;
        pathPendingRef.current.add(token);
        if (pathTimerRef.current !== null) return; // 已排队,批量合并
        pathTimerRef.current = window.setTimeout(() => {
          pathTimerRef.current = null;
          const batch = Array.from(pathPendingRef.current);
          pathPendingRef.current.clear();
          const go = window.go;
          if (!go?.main?.App?.ResolvePath || batch.length === 0) return;
          /* 执行前确认对话未切换:切换会清空 pending 并重建缓存,这里以当前
           * convId 为准(闭包里的 convId 就是发起时的值,可能已过期) */
          if (prevConvRef2.current !== convId) return;
          for (const t of batch) {
            go.main.App.ResolvePath(convId, t)
              .then((info) => {
                /* 无论存在与否都缓存:存在 → 渲染为链接;不存在 → 保持纯文本且不再重试。
                 * 回调到达时若已切换对话,丢弃结果(缓存已随切换清空,写入会串对话)。 */
                if (prevConvRef2.current !== convId) return;
                pathCacheRef.current.set(t, info || { exists: false, isDir: false, isExecutable: false, isText: false, size: 0, error: '未验证' });
                setPathVerified((v) => v + 1); // 触发重渲染,纯文本 → 链接(若存在)
              })
              .catch(() => undefined);
          }
        }, 120);
      },
    }),
    [convId]
  );
  /* 切换对话时清空缓存(工作区不同,匹配结果可能不同) */
  useEffect(() => {
    if (prevConvRef2.current !== convId) {
      prevConvRef2.current = convId;
      pathCacheRef.current = new Map();
      pathPendingRef.current = new Set();
      setPathVerified((v) => v + 1);
    }
  }, [convId]);

  /* 滚动跟随开关:
   *  - 用户发送消息(新增 user 消息)时打开
   *  - 用户上滑离开底部时关闭
   *  - 用户手动触底时重新打开
   *  - 一条回复流式接收完毕时禁用并关闭
   */
  const followRef = useRef(false);
  const prevLenRef = useRef(0);
  const wasStreamingRef = useRef(false);

  /* 是否位于底部:用于显示"滚动到底部"悬浮按钮 */
  const [atBottom, setAtBottom] = useState(true);

  /* 打开/切换对话:直接滚动到底部(无动画,长对话也一步到位) */
  const prevConvRef = useRef(convId);
  const firstRenderRef = useRef(true);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const switched = prevConvRef.current !== convId;
    prevConvRef.current = convId;
    if (firstRenderRef.current || switched) {
      firstRenderRef.current = false;
      const prev = el.style.scrollBehavior;
      el.style.scrollBehavior = 'auto';
      el.scrollTop = el.scrollHeight;
      el.style.scrollBehavior = prev;
      followRef.current = true;
      setAtBottom(true);
    }
  }, [convId, messages]);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (followRef.current) {
      el.scrollTop = el.scrollHeight;
      setAtBottom(true);
    }
  }, [messages]);

  /* 新用户消息 → 打开跟随 */
  useEffect(() => {
    const len = messages.length;
    if (len > prevLenRef.current) {
      const last = messages[len - 1];
      if (last && last.role === 'user') followRef.current = true;
    }
    prevLenRef.current = len;
  }, [messages]);

  /* 回复接收完毕 → 禁用跟随 */
  useEffect(() => {
    const last = messages[messages.length - 1];
    const isStreaming = !!last?.streaming;
    if (wasStreamingRef.current && !isStreaming) {
      followRef.current = false;
    }
    wasStreamingRef.current = isStreaming;
  }, [messages]);

  const handleScroll = () => {
    const el = ref.current;
    if (!el) return;
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
    followRef.current = nearBottom;
    setAtBottom(nearBottom);
  };

  const scrollToBottom = () => {
    const el = ref.current;
    if (!el) return;
    // 覆盖 CSS scroll-behavior: smooth,即时滚动到位,避免按钮状态与滚动动画时序错乱
    const prev = el.style.scrollBehavior;
    el.style.scrollBehavior = 'auto';
    el.scrollTop = el.scrollHeight;
    el.style.scrollBehavior = prev;
    followRef.current = true;
    setAtBottom(true);
  };

  return (
    <div className="messages-wrap">
      <div className="messages scroll" ref={ref} onScroll={handleScroll}>
        {messages.length === 0 ? (
          <EmptyState onChip={stable.onChip} />
        ) : (
          messages.map((m) => (
            <MessageItem
              key={m.id}
              convId={convId}
              msg={m}
              onSaveAttachment={stable.onSaveAttachment}
              onReadAttachment={stable.onReadAttachment}
              onReadInlineHtml={stable.onReadInlineHtml}
              onSaveFolder={stable.onSaveFolder}
              onRegenerate={stable.onRegenerate}
              onFork={stable.onFork}
              onEditMsg={stable.onEditMsg}
              onDeleteMsg={stable.onDeleteMsg}
              onReanswer={stable.onReanswer}
              onOpenPath={stable.onOpenPath}
              pathState={pathState}
              pathTick={pathVerified}
            />
          ))
        )}
      </div>
      {messages.length > 0 && !atBottom && (
        <button
          className="scroll-bottom-btn"
          title="滚动到底部"
          aria-label="滚动到底部"
          onClick={scrollToBottom}
        >
          <ArrowDownIcon />
        </button>
      )}
    </div>
  );
}
