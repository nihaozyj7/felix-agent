import { memo, useEffect, useMemo, useRef, useState } from 'react';
import type { AgentStep, Attachment, AttachmentBatch, Block, ChatMessage, ReplyStats } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { renderInline } from '../utils/inline';
import { copyText } from '../utils/clipboard';
import { toolLabel } from '../utils/toolNames';
import { CodeBlock } from './CodeBlock';
import { HtmlPreview } from './HtmlPreview';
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
}: {
  block: Block;
  pk: string;
  streaming: boolean;
  /** 是否为最后一个块:流式时在其最后一行文本末尾追加光标 */
  cursorAtEnd: boolean;
}) {
  const cursor = cursorAtEnd ? <span className="stream-cursor" /> : null;
  switch (block.type) {
    case 'p':
      return (
        <p className="md-block">
          {renderInline(block.text, pk)}
          {cursor}
        </p>
      );
    case 'h1':
      return (
        <h1 className="md-block">
          {renderInline(block.text, pk)}
          {cursor}
        </h1>
      );
    case 'h2':
      return (
        <h2 className="md-block">
          {renderInline(block.text, pk)}
          {cursor}
        </h2>
      );
    case 'h3':
      return (
        <h3 className="md-block">
          {renderInline(block.text, pk)}
          {cursor}
        </h3>
      );
    case 'h4':
      return (
        <h4 className="md-block">
          {renderInline(block.text, pk)}
          {cursor}
        </h4>
      );
    case 'hr':
      return <hr className="md-block" />;
    case 'ul':
      return (
        <ul className="md-block">
          {block.items.map((it, i) => (
            <li key={i}>
              {renderInline(it, `${pk}-li${i}`)}
              {cursorAtEnd && i === block.items.length - 1 ? cursor : null}
            </li>
          ))}
        </ul>
      );
    case 'quote':
      return (
        <blockquote className="md-block">
          {block.text.split('\n').map((line, i) => (
            <span key={i}>
              {renderInline(line, `${pk}-q${i}`)}
              {cursorAtEnd && i === block.text.split('\n').length - 1 ? cursor : null}
              {i < block.text.split('\n').length - 1 && <br />}
            </span>
          ))}
        </blockquote>
      );
    case 'code':
      return (
        <div className="md-block">
          <CodeBlock code={block.text} lang={block.lang} streaming={streaming} />
        </div>
      );
    case 'table':
      return (
        <div className="md-block">
          <table className="md-table">
            <thead>
              <tr>
                {block.headers.map((h, hi) => (
                  <th key={hi}>{renderInline(h, `${pk}-th${hi}`)}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((r, ri) => (
                <tr key={ri}>
                  {r.map((c, ci) => (
                    <td key={ci}>{renderInline(c, `${pk}-td${ri}-${ci}`)}</td>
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

/* ============ 工具调用步骤(agent 模式:摘要条 + 点击弹出层展开) ============ */
function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

function ToolSteps({ steps }: { steps: AgentStep[] }) {
  const [open, setOpen] = useState(false);
  if (steps.length === 0) return null;
  const doneCount = steps.filter((s) => s.status === 'done').length;
  const running = steps.some((s) => s.status === 'running');
  const denied = steps.some((s) => s.status === 'denied');
  const failed = steps.some((s) => s.status === 'error');
  const nameOf = (s: AgentStep) => s.label || toolLabel(s.tool);

  return (
    <>
      <button
        className="tool-steps-bar"
        title="点击查看工具调用详情"
        onClick={() => setOpen(true)}
      >
        <span className="tool-steps-bar-icon">⚙</span>
        <span className="tool-steps-bar-text">
          工具调用 ·{' '}
          {steps.map((s, i) => (
            <span key={s.id}>
              {i > 0 && <span className="tool-sep"> → </span>}
              <span
                className={`tool-label ${
                  s.status === 'running' ? 'tool-running' : s.status === 'error' ? 'tool-failed' : s.status === 'denied' ? 'tool-denied' : ''
                }`}
              >
                {nameOf(s)}
              </span>
            </span>
          ))}
        </span>
        <span className="tool-steps-bar-state">
          {running ? '执行中…' : `${doneCount}/${steps.length} 完成`}
          {failed ? ' · 有失败' : ''}
          {denied ? ' · 有拒绝' : ''}
        </span>
      </button>

      {open && (
        <div className="overlay" onClick={() => setOpen(false)}>
          <div className="dialog toolsteps-dialog" onClick={(e) => e.stopPropagation()}>
            <div className="dialog-head">
              <span className="toolask-title">工具调用详情</span>
              <button className="icon-btn" aria-label="关闭" onClick={() => setOpen(false)}>
                <CloseIcon />
              </button>
            </div>
            <div className="dialog-body toolsteps-list scroll">
              {steps.map((s) => (
                <div key={s.id} className={`tool-step ${s.status}`}>
                  <div className="tool-step-head">
                    <span className={`tool-step-dot ${s.status}`}></span>
                    <code className={`tool-step-name ${s.status === 'running' ? 'tool-running' : ''}`}>{nameOf(s)}</code>
                    <span className="tool-step-state">
                      {s.status === 'running' ? '运行中…' : s.status === 'done' ? '完成' : s.status === 'denied' ? '已拒绝' : '失败'}
                    </span>
                  </div>
                  {s.args && s.args !== '{}' && <pre className="tool-step-args">{s.args}</pre>}
                  {s.result && <pre className="tool-step-result">{s.result}</pre>}
                  {s.attachments && s.attachments.length > 0 && (
                    <div className="tool-step-files">
                      {s.attachments.map((a) => (
                        <span key={a.path} className="tool-step-file" title={a.path}>
                          📎 {a.name} ({fmtSize(a.size)})
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </div>
        </div>
      )}
    </>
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

  return (
    <>
      <div className="msg-attachments">
        {batches.map((b, bi) => (
          <div key={bi} className="attach-group-card">
            <div className="attach-group-head">
              <span className="attach-group-title">📁 {b.group || '文件'}</span>
              {b.intro && <span className="attach-group-intro">{b.intro}</span>}
            </div>
            <div className="attach-group-files">
              {b.files.map((a) => (
                <div key={a.path} className="attach-file-row" title={a.path}>
                  <span className="attach-file-name">📄 {a.name}</span>
                  <span className="attach-file-size">{fmtSize(a.size)}</span>
                  <div className="attach-file-ops">
                    {isHtml(a.name) && (
                      <button className="btn-outline small" disabled={busy} onClick={() => void openPreview(a)}>
                        运行并预览
                      </button>
                    )}
                    <button className="btn-outline small" onClick={() => onSave(a.path)}>
                      另存为
                    </button>
                  </div>
                </div>
              ))}
            </div>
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
        ))}
      </div>
      {preview && (
        <HtmlPreview title={`HTML 预览 · ${preview.name}`} html={preview.html} onClose={() => setPreview(null)} />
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
}: MessageItemProps) {
  /* blocks 依赖 text 缓存,避免流式更新时反复解析全文 */
  const blocks = useMemo<Block[]>(
    () => (msg.blocks && msg.blocks.length ? msg.blocks : markdownToBlocks(msg.text || '')),
    [msg.text, msg.blocks]
  );

  /* 展示附件批次:按工具步骤分组(一次 show_files 调用 = 一批,共享 group/intro) */
  const batches = useMemo<AttachmentBatch[]>(
    () =>
      (msg.steps || [])
        .filter((s) => s.attachments && s.attachments.length > 0)
        .map((s) => ({
          group: (s.attachments || [])[0]?.group || '',
          intro: (s.attachments || [])[0]?.intro || '',
          files: s.attachments || [],
        })),
    [msg.steps]
  );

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
              {msg.steps && msg.steps.length > 0 && <ToolSteps steps={msg.steps} />}
              {blocks.map((b, i) => (
                <BlockView
                  key={i}
                  block={b}
                  pk={`m${i}`}
                  streaming={!!msg.streaming}
                  cursorAtEnd={!!msg.streaming && (msg.text?.length ?? 0) > 0 && i === blocks.length - 1}
                />
              ))}
              <Attachments
                batches={batches}
                onSave={onSaveAttachment}
                onRead={onReadAttachment}
                onReadInlineHtml={onReadInlineHtml}
                onSaveFolder={onSaveFolder}
              />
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
}: MessageListProps) {
  const ref = useRef<HTMLDivElement>(null);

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
          <EmptyState onChip={onChip} />
        ) : (
          messages.map((m) => (
            <MessageItem
              key={m.id}
              convId={convId}
              msg={m}
              onSaveAttachment={onSaveAttachment}
              onReadAttachment={onReadAttachment}
              onReadInlineHtml={onReadInlineHtml}
              onSaveFolder={onSaveFolder}
              onRegenerate={onRegenerate}
              onFork={onFork}
              onEditMsg={onEditMsg}
              onDeleteMsg={onDeleteMsg}
              onReanswer={onReanswer}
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
