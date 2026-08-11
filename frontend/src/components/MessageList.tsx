import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import type { Attachment, AttachmentBatch, Block, ChatMessage, ReplyStats, Seg } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { renderInline } from '../utils/inline';
import { copyText } from '../utils/clipboard';
import { toolLabel } from '../utils/toolNames';
import { stripToolTokens } from '../utils/toolTokens';
import { isToolSeg, legacyToSegments, segmentsToFullText, segmentsToThink } from '../streamModel';
import { CodeBlock } from './CodeBlock';
import { HtmlPreview } from './HtmlPreview';
import { TextPreview, isTextFile } from './TextPreview';
import { Portal } from './Portal';
import {
  ArrowDownIcon,
  BodyIcon,
  CheckIcon,
  CloseIcon,
  CopyIcon,
  EditIcon,
  ForkIcon,
  LogoIcon,
  RefreshIcon,
  StepChevronIcon,
  ThinkIcon,
  ToolIcon,
  TrashIcon,
  UserIcon,
} from './icons';

/** 工具段类型(渲染组件统一接收) */
type ToolSeg = Extract<Seg, { type: 'tool' }>;

/* ============ 内容块渲染 ============ */
function BlockView({
  block,
  pk,
  streaming,
  cursorAtEnd,
  onOpenPath,
}: {
  block: Block;
  pk: string;
  streaming: boolean;
  /** 是否为最后一个块:流式时在其最后一行文本末尾追加光标 */
  cursorAtEnd: boolean;
  /** 点击路径/本地链接时打开(气泡路径点击) */
  onOpenPath: (path: string) => void;
}) {
  const cursor = cursorAtEnd ? <span className="stream-cursor" /> : null;
  switch (block.type) {
    case 'p':
      return (
        <p className="md-block">
          {renderSegments(block.text, { pk, onOpenPath, cursor })}
        </p>
      );
    case 'h1':
      return (
        <h1 className="md-block">
          {renderSegments(block.text, { pk, onOpenPath, cursor })}
        </h1>
      );
    case 'h2':
      return (
        <h2 className="md-block">
          {renderSegments(block.text, { pk, onOpenPath, cursor })}
        </h2>
      );
    case 'h3':
      return (
        <h3 className="md-block">
          {renderSegments(block.text, { pk, onOpenPath, cursor })}
        </h3>
      );
    case 'h4':
      return (
        <h4 className="md-block">
          {renderSegments(block.text, { pk, onOpenPath, cursor })}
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
                onOpenPath,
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
                onOpenPath,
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
                  <th key={hi}>{renderSegments(h, { pk: `${pk}-th${hi}`, onOpenPath })}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((r, ri) => (
                <tr key={ri}>
                  {r.map((c, ci) => (
                    <td key={ci}>{renderSegments(c, { pk: `${pk}-td${ri}-${ci}`, onOpenPath })}</td>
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

/* ============ 过程步骤卡片(参考 tool-call-reply-demo 的 .step) ============ */
/** 步骤卡片通用壳:头部(图标+标题+单行摘要+meta+chevron)+可折叠内容区。
 * open 控制展开;头部点击切换(用户可手动展开/收起)。 */
function StepCard({
  className,
  label,
  icon,
  preview,
  meta,
  open,
  onToggle,
  children,
}: {
  className?: string;
  label: string;
  icon?: ReactNode;
  preview?: ReactNode;
  meta?: ReactNode;
  open: boolean;
  onToggle: () => void;
  children?: ReactNode;
}) {
  return (
    <div className={`step ${className || ''} ${open ? 'open' : ''}`.trim()}>
      <button className="step-head" aria-expanded={open} onClick={onToggle}>
        {icon && <span className="step-icon">{icon}</span>}
        <span className="step-label">{label}</span>
        {preview && <span className="step-preview">{preview}</span>}
        {meta && <span className="step-meta">{meta}</span>}
        <StepChevronIcon className="step-chevron" />
      </button>
      <div className="step-body">
        <div className="step-inner">
          <div className="step-content">{children}</div>
        </div>
      </div>
    </div>
  );
}

/** 单行截断(步骤卡片头部摘要) */
function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

/* ============ 思考过程步骤卡片(流式中展开,播完自动折叠) ============ */
function ThinkingStep({
  text,
  streaming,
  roundInfo,
}: {
  text: string;
  streaming: boolean;
  /** 完成后 meta 显示的分段信息(如「第 1/3 段」;空则显示「已输出」) */
  roundInfo?: string;
}) {
  /* 流式中展开,播完(streaming=false)自动折叠;用户可手动点击头部切换 */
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
    <StepCard
      className="thought"
      label="思考过程"
      icon={<ThinkIcon />}
      preview={text ? truncate(text, 30) : undefined}
      meta={
        <>
          <span className={`dot ${streaming ? 'running' : 'done'}`} />
          {streaming ? '正在输出…' : roundInfo || '已输出'}
        </>
      }
      open={open}
      onToggle={() => setOpen((o) => !o)}
    >
      <div className="thought-text" ref={bodyRef}>
        {lines.map((line, i) => (
          <span key={i} className="think-line">
            {line}
            {streaming && i === lines.length - 1 && <span className="stream-cursor" />}
            {i < lines.length - 1 && <br />}
          </span>
        ))}
      </div>
    </StepCard>
  );
}

/* ============ 正文内容步骤卡片(中间输出;流式中展开,播完自动折叠) ============ */
function BodyStep({
  seg,
  pk,
  onOpenPath,
}: {
  seg: Extract<Seg, { type: 'text' }>;
  pk: string;
  onOpenPath: (path: string) => void;
}) {
  const { open } = seg;
  const streaming = open;
  /* 流式中展开,播完(streaming=false)自动折叠;用户可手动点击头部切换 */
  const [openState, setOpenState] = useState(streaming);
  useEffect(() => {
    setOpenState(streaming);
  }, [streaming]);
  const blocks = useMemo(() => markdownToBlocks(seg.text), [seg.text]);
  return (
    <StepCard
      className="body-step"
      label="正文内容"
      icon={<BodyIcon />}
      preview={seg.text ? truncate(seg.text, 30) : undefined}
      meta={
        <>
          <span className={`dot ${streaming ? 'running' : 'done'}`} />
          {streaming ? '正在输出…' : '已输出'}
        </>
      }
      open={openState}
      onToggle={() => setOpenState((o) => !o)}
    >
      <div className="step-markdown">
        {blocks.map((b, bi) => (
          <BlockView
            key={bi}
            block={b}
            pk={`${pk}-${bi}`}
            streaming={streaming}
            cursorAtEnd={streaming && bi === blocks.length - 1}
            onOpenPath={onOpenPath}
          />
        ))}
        {streaming && blocks.length === 0 && <span className="stream-cursor" />}
      </div>
    </StepCard>
  );
}

/* ============ 最终答案气泡(最后一段正文;始终展开,不做卡片) ============ */
function FinalAnswer({
  seg,
  pk,
  onOpenPath,
}: {
  seg: Extract<Seg, { type: 'text' }>;
  pk: string;
  onOpenPath: (path: string) => void;
}) {
  const { open } = seg;
  const streaming = open;
  const blocks = useMemo(() => markdownToBlocks(seg.text), [seg.text]);
  return (
    <div className="final-answer">
      {/* 复用 .bubble.ai 样式:weak-card 背景 + 宽松内边距与行高 */}
      <div className="bubble ai">
        {blocks.map((b, bi) => (
          <BlockView
            key={bi}
            block={b}
            pk={`${pk}-${bi}`}
            streaming={streaming}
            cursorAtEnd={streaming && bi === blocks.length - 1}
            onOpenPath={onOpenPath}
          />
        ))}
        {streaming && blocks.length === 0 && <span className="stream-cursor" />}
      </div>
    </div>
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

/** 渲染文本段:普通文本走 renderInline(段模型下文本内不再含工具占位符) */
function renderSegments(
  text: string,
  opts: {
    pk: string;
    onOpenPath: (path: string) => void;
    cursor?: ReactNode;
  }
): ReactNode[] {
  const { pk, onOpenPath, cursor } = opts;
  const parts: ReactNode[] = [];
  if (text) parts.push(...renderInline(text, `${pk}-r`, onOpenPath));
  if (cursor) parts.push(cursor);
  return parts;
}

/** 内联工具条:跟随在段序列中,不单独占行;点击打开详情并定位到该工具。
 * 点击具体工具标签 → 详情定位并展开该工具;点击条的其他空白处 → 定位到第一个。
 * 只显示工具名,不再展示参数摘要与用时等额外信息;运行中/失败/已拒绝/已中断各有状态样式。
 * memo + areEqual(引用比较):段元素来自 msg.segments(引用随 setChat 稳定),
 * 流式输出期间父级每帧重渲染时元素引用不变 → 跳过工具条重渲染。 */
const ToolStepsInline = memo(
  function ToolStepsInline({
    steps,
    onOpen,
  }: {
    steps: ToolSeg[];
    onOpen: (id: string) => void;
  }) {
    const running = steps.some((s) => s.status === 'running');
    const failed = steps.some((s) => s.status === 'error');
    const denied = steps.some((s) => s.status === 'denied');
    const done = !running && !failed && !denied;
    /* 连续的相同工具合并为一组显示(如 列出目录 → 列出目录 显示为 列出目录x2) */
    const groups: { name: string; steps: ToolSeg[] }[] = [];
    for (const s of steps) {
      const name = s.label || toolLabel(s.tool);
      const last = groups[groups.length - 1];
      if (last && last.name === name) last.steps.push(s);
      else groups.push({ name, steps: [s] });
    }
    return (
      <span
        className={`tool-steps-inline${running ? ' running' : ''}${failed ? ' failed' : ''}${denied ? ' denied' : ''}${done ? ' done' : ''}`}
        onClick={() => onOpen(steps[0]?.id)}
        title={running ? '工具执行中,点击查看详情' : '工具调用,点击查看详情'}
      >
        {groups.map((g, gi) => {
          const gRunning = g.steps.some((s) => s.status === 'running');
          const gFailed = g.steps.some((s) => s.status === 'error');
          const gDenied = g.steps.some((s) => s.status === 'denied');
          /* 定位目标:优先组内失败/拒绝的步骤,便于点击直达问题处;否则第一个 */
          const focus = g.steps.find((s) => s.status === 'error' || s.status === 'denied') || g.steps[0];
          return (
            <span key={focus.id}>
              {gi > 0 && <span className="tool-sep"> → </span>}
              <span
                className={`tool-label ${gRunning ? 'tool-running' : gFailed ? 'tool-failed' : gDenied ? 'tool-denied' : ''}`}
                onClick={(e) => {
                  e.stopPropagation();
                  onOpen(focus.id);
                }}
                title={
                  gRunning
                    ? '工具执行中,点击查看详情'
                    : g.steps.length > 1
                    ? `连续调用 ${g.steps.length} 次,点击查看详情`
                    : '点击查看该工具详情'
                }
              >
                {g.name}
                {g.steps.length > 1 && <span className="tool-count">x{g.steps.length}</span>}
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
function fmtDur(s: ToolSeg): string {
  if (typeof s.durMs !== 'number') return '—';
  return s.durMs < 1000 ? `${s.durMs} ms` : `${(s.durMs / 1000).toFixed(1)} s`;
}

/** 工具调用详情弹出层:纵向时间线。
 * 每个项目展示:工具名称 / 起始时间 / 调用用时,以及单行「工具输入」「工具输出」摘要;
 * 点击项目展开完整输入输出与附件。
 * focusId:打开时定位(滚动)到该工具并自动展开,只滚动对话框内部列表,不带动外层聊天滚动。 */
function ToolStepsDialog({ steps, focusId, onClose }: { steps: ToolSeg[]; focusId?: string | null; onClose: () => void }) {
  const nameOf = (s: ToolSeg) => s.label || toolLabel(s.tool);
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
  const stateText = (s: ToolSeg) =>
    s.status === 'running'
      ? '运行中…'
      : s.status === 'done'
      ? '完成'
      : s.status === 'denied'
      ? '已拒绝'
      : s.status === 'interrupted'
      ? '已中断'
      : '失败';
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
      // HTML 附件统一走内联预览(Go 端把相对 css/js/图片内联为自包含文档);
      // 失败时不再回退 ReadAttachment(避免两条读取链路并存,保留最优一条)
      const html = await onReadInlineHtml(a.path);
      if (html !== null) {
        setPreview({ name: a.name, html });
      }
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
  /** 流式回复的渲染播放速率(字符/秒) */
  streamRate: number;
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

const MessageItem = memo(function MessageItem({
  convId,
  msg,
  streamRate,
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
}: MessageItemProps) {
  /* 渲染段序列:播放中(streaming)优先用 App 层生成的播放视图 msg.view(截断文本 +
   * 段展开状态);否则用数据 segments(全量);旧数据(text/think/steps)渲染时转换 */
  const segs = useMemo<Seg[]>(
    () =>
      msg.view && msg.streaming
        ? msg.view
        : msg.segments && msg.segments.length > 0
        ? msg.segments
        : legacyToSegments(msg),
    [msg.view, msg.streaming, msg.segments, msg.text, msg.think, msg.steps]
  );
  /* 工具段(参与工具条/详情);show_files 展示类单独渲染附件卡片 */
  const toolSegs = useMemo<ToolSeg[]>(() => segs.filter(isToolSeg), [segs]);
  /* 思考段(思考卡片 meta 显示「第 X/N 段」分段信息) */
  const thinkSegs = useMemo(() => segs.filter((s) => s.type === 'think'), [segs]);
  /* 最后一段正文 id:渲染为最终答案气泡;之前的正文段为「正文内容」卡片 */
  const lastTextId = useMemo(() => {
    let last: string | undefined;
    for (const s of segs) if (s.type === 'text') last = s.id;
    return last;
  }, [segs]);
  const toolBarSegs = useMemo<ToolSeg[]>(
    () => toolSegs.filter((s) => s.tool !== 'show_files'),
    [toolSegs]
  );

  /* 工具调用折叠:所有工具段已进入终态(无执行中),且最后一个工具段之后还有正文段
   * (工具调用后模型已开始输出答案)——此时把段流中的工具条折叠成消息上方一个
   * 「工具调用 xN」入口,让答案正文不被中间过程干扰。流式中若有新的工具段
   * (running)则自动恢复内联显示。 */
  const toolsCollapsed = useMemo(() => {
    if (toolBarSegs.length === 0) return false;
    if (toolBarSegs.some((s) => s.status === 'running')) return false;
    let lastToolIdx = -1;
    for (let i = 0; i < segs.length; i++) {
      const s = segs[i];
      if (s.type === 'tool' && s.tool !== 'show_files') lastToolIdx = i;
    }
    if (lastToolIdx < 0) return false;
    return segs.slice(lastToolIdx + 1).some((s) => s.type === 'text');
  }, [segs, toolBarSegs]);

  /* 内联工具条点击 → 详情弹出层:记录当前点击的工具 id,打开时定位到它。
   * useCallback 稳定引用:ToolStepsInline 是 memo 组件,引用不稳定会让 memo 失效,
   * 流式输出期间父级每帧重渲染时工具条也跟着重渲染。 */
  const [toolOpen, setToolOpen] = useState(false);
  const [toolFocusId, setToolFocusId] = useState<string | null>(null);
  const handleToolClick = useCallback((id: string) => {
    setToolFocusId(id);
    setToolOpen(true);
  }, []);

  const [copied, setCopied] = useState(false);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');

  const handleCopy = () => {
    /* 复制全文:正文段(含 --- 分隔);旧消息回退 msg.text */
    copyText(segmentsToFullText(segs) || msg.text || '')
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
        {editing ? (
          <div className="bubble ai">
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
          </div>
        ) : (
          <div className="ai-col">
            {/* 折叠入口:工具调用已全部结束且正文已越过最后一个工具,正文流中不再内联工具条 */}
            {toolsCollapsed && toolBarSegs.length > 0 && (
              <button
                className="tool-collapsed-bar"
                onClick={(e) => {
                  e.stopPropagation();
                  /* 打开详情弹窗并定位到第一个工具 */
                  setToolFocusId(toolBarSegs[0].id);
                  setToolOpen(true);
                }}
                title={`${toolBarSegs.length} 次工具调用,点击查看详情`}
              >
                ⚙ 工具调用 x{toolBarSegs.length}
              </button>
            )}
            {/* 段序列渲染:思考段 → 思考卡片;正文段 → 中间「正文内容」卡片 / 最后一段「最终答案」气泡;
             * 工具段 → 内联工具条/附件。顺序由段序列保证(数据驱动),工具位置即段序,不依赖文本锚点。
             * 播放中 segments 来自 msg.view(App 层播放视图:已截断文本/段展开状态)。 */}
            {(() =>
              segs.map((seg, i) => {
                if (seg.type === 'think') {
                  const idx = thinkSegs.findIndex((s) => s.id === seg.id);
                  const roundInfo =
                    thinkSegs.length > 1
                      ? `第 ${seg.round ?? idx + 1}/${thinkSegs.length} 段`
                      : undefined;
                  return <ThinkingStep key={seg.id} text={seg.text} streaming={seg.open} roundInfo={roundInfo} />;
                }
                if (seg.type === 'text') {
                  /* 最后一段正文 = 最终答案气泡(始终展开,不做卡片);之前正文段 = 「正文内容」卡片 */
                  if (seg.id === lastTextId) {
                    return <FinalAnswer key={seg.id} seg={seg} pk={`m${i}`} onOpenPath={onOpenPath} />;
                  }
                  return <BodyStep key={seg.id} seg={seg} pk={`m${i}`} onOpenPath={onOpenPath} />;
                }
                /* tool 段 */
                if (seg.tool === 'show_files' && seg.attachments && seg.attachments.length > 0) {
                  /* 展示附件:一批文件一张卡片(show_files 调用本身不显示工具条) */
                  return (
                    <Attachments
                      key={seg.id}
                      batches={[
                        {
                          group: seg.attachments[0].group || '',
                          intro: seg.attachments[0].intro || '',
                          files: seg.attachments,
                        },
                      ]}
                      onSave={onSaveAttachment}
                      onRead={onReadAttachment}
                      onReadInlineHtml={onReadInlineHtml}
                      onSaveFolder={onSaveFolder}
                    />
                  );
                }
                if (seg.tool === 'show_files') return null; // 无附件的 show_files 调用不显示
                if (toolsCollapsed) return null; // 折叠态:工具条从段流中移除,统一走顶部入口
                return <ToolStepsInline key={seg.id} steps={[seg]} onOpen={handleToolClick} />;
              }))()}
            {toolOpen && toolSegs.length > 0 && (
              <ToolStepsDialog steps={toolSegs} focusId={toolFocusId} onClose={() => setToolOpen(false)} />
            )}
          </div>
        )}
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
            <StatsLine
              stats={msg.stats}
              totalChars={segmentsToFullText(segs).length + segmentsToThink(segs).length}
            />
          )}
        </div>
      </div>
    </div>
  );
});

/* ============ 空状态 ============ */
function EmptyState() {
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
  /** 当前是否有流式回复在接收(自动滚动跟随仅流式期间生效) */
  streaming: boolean;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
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
  /** 消息流末尾的附加内容(如对话结束自动 diff 卡片);渲染在滚动区内部,随消息滚动 */
  footer?: ReactNode;
}

export function MessageList({
  convId,
  messages,
  streaming,
  streamRate,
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
  footer,
}: MessageListProps) {
  const ref = useRef<HTMLDivElement>(null);

  /* 回调稳定化(性能关键):父组件(App)每次渲染都会重建全部回调引用,若直接透传,
   * MessageItem 的 memo 会因回调 props 变化而全部失效——流式输出期间 App 每帧
   * setChat 重渲染,导致所有历史消息每帧全量重渲染,是主要卡顿来源。
   * 这里用 ref 保存最新回调,对外只暴露空依赖的稳定包装(调用时始终走最新实现,
   * 行为与直接透传完全一致),让非目标消息的 memo 生效。 */
  const cbRef = useRef({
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

  /* 滚动跟随:仅在"用户主动滚动"时打断。
   *  - 用户发送消息(新增 user 消息)时强制打开跟随并立即滚到底
   *  - 用户向上滚动(内容高度不变时 scrollTop 减小 = 滚轮向上/拖拽滚动条/键盘)时取消
   *  - 用户向下滚回底部时恢复
   *  - 内容高度变化(打字机文本增长/流式渲染中间状态导致的布局波动)引发的
   *    scrollTop 被动调整,不视为用户滚动,不打断跟随——这是关键:流式渲染中
   *    内容高度会自行波动(如代码块/表格等中间态解析、消息重排),浏览器会把
   *    scrollTop 自动拉回,若按"距底距离"判定会被误判为"用户离开底部",
   *    导致跟随被错误取消、后续输出不再滚动。 */
  const followRef = useRef(false);
  const prevLenRef = useRef(0);
  /* 上一次滚动位置与内容高度:用于区分"用户滚动"与"内容高度变化" */
  const lastScrollTopRef = useRef(0);
  const lastScrollHRef = useRef(0);

  /* 是否位于底部:用于显示"滚动到底部"悬浮按钮 */
  const [atBottom, setAtBottom] = useState(true);

  /* 打开/切换对话:直接滚动到底部(长对话也一步到位) */
  const prevConvRef = useRef(convId);
  const firstRenderRef = useRef(true);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const switched = prevConvRef.current !== convId;
    prevConvRef.current = convId;
    if (firstRenderRef.current || switched) {
      firstRenderRef.current = false;
      el.scrollTop = el.scrollHeight;
      followRef.current = true;
      setAtBottom(true);
    }
  }, [convId, messages]);

  /* 是否仍有消息在流式接收或打字机播放(done 后剩余内容播放期间也跟随滚动) */
  const anyLive = useMemo(
    () => streaming || messages.some((m) => m.streaming),
    [streaming, messages]
  );

  /* 流式/播放期间持续跟随:内容增长时跟着滚到底。
   * 用 useLayoutEffect(同步于 DOM 提交之后)避免 paint 后的一帧闪烁;
   * 仅流式接收期间生效(平时无新内容,不做跟随,节省性能)。 */
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !anyLive) return;
    if (followRef.current) {
      el.scrollTop = el.scrollHeight;
      setAtBottom(true);
    }
  }, [messages, anyLive]);

  /* 新用户消息 → 打开跟随并立即滚到底。
   * 注意:发送消息时 App.tsx 把 user 消息与 AI 占位消息同一批次加入,最后一条是
   * role='ai' 的占位,不能按「最后一条是 user」判定;改为检查新增消息中是否含 user。
   * 用 useLayoutEffect(同步于 DOM 提交后,scrollHeight 已含新消息)并追加一帧
   * 双保险:首 chunk 到来前没有新的 messages 变化触发再次滚动,必须一次到位,
   * 否则会停在"差一点"的位置。 */
  useLayoutEffect(() => {
    const len = messages.length;
    if (len > prevLenRef.current) {
      const added = messages.slice(prevLenRef.current);
      if (added.some((m) => m.role === 'user')) {
        followRef.current = true;
        const el = ref.current;
        if (el) {
          el.scrollTop = el.scrollHeight;
          setAtBottom(true);
          console.log('[scroll] 发送消息:强制滚到底', { top: el.scrollTop, max: el.scrollHeight - el.clientHeight, len: messages.length });
          /* 布局完全稳定后再确保一次到底(双保险) */
          requestAnimationFrame(() => {
            if (el.scrollTop < el.scrollHeight - el.clientHeight - 2) {
              el.scrollTop = el.scrollHeight;
            }
          });
        }
      }
    }
    prevLenRef.current = len;
  }, [messages]);

  /* 滚动处理:区分"用户主动滚动"与"内容高度变化导致的被动位移"。
   * 仅流式接收期间维护自动跟随;平时(无新内容)只更新"滚动到底部"按钮状态,
   * 不做跟随判定,节省性能。
   *  - 内容高度不变时 scrollTop 减小 = 用户主动上滑(滚轮向上/拖拽滚动条/键盘)
   *    → 取消跟随;滚回底部附近 → 恢复跟随
   *  - 内容高度变化(打字机增长/流式渲染布局波动)且正在跟随 → 不被视为用户滚动,
   *    直接滚回新底部(覆盖浏览器对 scrollTop 的 clamp 回拉,消除悬空) */
  const handleScroll = () => {
    const el = ref.current;
    if (!el) return;
    const st = el.scrollTop;
    const nearBottom = el.scrollHeight - st - el.clientHeight < 40;
    setAtBottom(nearBottom);
    /* 非流式期间不维护自动跟随(节省性能) */
    if (!anyLive) return;
    const scrollH = el.scrollHeight;
    const contentChanged = Math.abs(scrollH - lastScrollHRef.current) > 2;
    lastScrollHRef.current = scrollH;
    if (!contentChanged) {
      /* 内容没变:scrollTop 变化只可能来自用户操作 */
      const delta = st - lastScrollTopRef.current;
      if (delta < -1) {
        /* 用户向上滚动 → 取消自动跟随 */
        followRef.current = false;
        console.log('[scroll] 用户上滑,取消跟随', { st });
      } else if (nearBottom) {
        /* 用户滚回底部 → 恢复自动跟随 */
        followRef.current = true;
      }
    } else if (followRef.current) {
      /* 内容高度变化且正在跟随:滚回新底部,不被视为用户滚动 */
      el.scrollTop = el.scrollHeight;
      setAtBottom(true);
      lastScrollTopRef.current = el.scrollTop;
      return;
    }
    lastScrollTopRef.current = st;
  };

  const scrollToBottom = () => {
    const el = ref.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
    followRef.current = true;
    setAtBottom(true);
  };

  /* footer(对话结束 diff 卡片)出现时滚到底部,保证用户看得到 */
  useEffect(() => {
    if (footer) scrollToBottom();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [footer]);

  return (
    <div className="messages-wrap">
      <div className="messages scroll" ref={ref} onScroll={handleScroll}>
        {messages.length === 0 ? (
          <EmptyState />
        ) : (
          messages.map((m) => (
            <MessageItem
              key={m.id}
              convId={convId}
              msg={m}
              streamRate={streamRate}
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
            />
          ))
        )}
        {/* 消息流末尾附加内容(如对话结束自动 diff 卡片) */}
        {footer}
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
