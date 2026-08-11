import { useEffect, useMemo, useRef, useState } from 'react';
import type { Block } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { renderInline } from '../utils/inline';
import { CloseIcon } from './icons';
import { CodeBlock } from './CodeBlock';
import { Portal } from './Portal';

/** 是否 markdown 文件(md 附件走渲染预览,其余文本走行号视图) */
export function isMarkdownFile(name: string): boolean {
  return /\.(md|markdown)$/i.test(name);
}

/** 文本文件扩展名白名单:这些文件的附件可提供文本预览 */
const TEXT_EXT_RE =
  /\.(md|markdown|txt|text|json|js|jsx|ts|tsx|css|scss|less|html?|xml|yml|yaml|toml|ini|cfg|conf|log|csv|tsv|sql|sh|bat|cmd|ps1|py|go|java|c|h|cpp|hpp|rs|rb|php|vue|svelte|env|properties|dockerfile|gradle|lock|gitignore)$/i;

/** 是否为可预览的文本文件(Dockerfile 等无扩展名特判) */
export function isTextFile(name: string): boolean {
  return TEXT_EXT_RE.test(name) || /^dockerfile$/i.test(name.trim());
}

interface TextPreviewProps {
  title: string;
  /** 附件场景:文件路径 + 读取回调(异步读取内容) */
  path?: string;
  onRead?: (path: string) => Promise<string | null>;
  /** 气泡路径场景:内容已由后端 ReadTextPreview 读好,直接渲染(不再异步读取) */
  content?: string;
  /** content 模式下内容是否被截断(Go 端仅返回前 1MB) */
  truncated?: boolean;
  onClose: () => void;
}

/** 单个 markdown 块渲染(复用消息气泡的解析:md 解析 + 行内样式 + 代码块) */
function MdBlockView({ block, pk }: { block: Block; pk: string }) {
  switch (block.type) {
    case 'p':
      return <p className="md-block">{renderInline(block.text, pk)}</p>;
    case 'h1':
      return <h1 className="md-block">{renderInline(block.text, pk)}</h1>;
    case 'h2':
      return <h2 className="md-block">{renderInline(block.text, pk)}</h2>;
    case 'h3':
      return <h3 className="md-block">{renderInline(block.text, pk)}</h3>;
    case 'h4':
      return <h4 className="md-block">{renderInline(block.text, pk)}</h4>;
    case 'hr':
      return <hr className="md-block" />;
    case 'ul':
      return (
        <ul className="md-block">
          {block.items.map((it, i) => (
            <li key={i}>{renderInline(it, `${pk}-li${i}`)}</li>
          ))}
        </ul>
      );
    case 'quote':
      return (
        <blockquote className="md-block">
          {block.text.split('\n').map((line, i) => (
            <span key={i}>
              {renderInline(line, `${pk}-q${i}`)}
              {i < block.text.split('\n').length - 1 && <br />}
            </span>
          ))}
        </blockquote>
      );
    case 'code':
      return <CodeBlock code={block.text} lang={block.lang} />;
    case 'table':
      return (
        <table className="md-table md-block">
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
      );
    default:
      return null;
  }
}

/** 纯文本 + 行号视图(非 markdown 文件);超大文件截断保护 */
const MAX_PREVIEW_LINES = 20000;

function LinesView({ content }: { content: string }) {
  const lines = useMemo(() => content.split('\n'), [content]);
  const truncated = lines.length > MAX_PREVIEW_LINES;
  const shown = truncated ? lines.slice(0, MAX_PREVIEW_LINES) : lines;
  return (
    <div className="text-preview-lines">
      {shown.map((line, i) => (
        <div key={i} className="preview-line">
          <span className="preview-line-no">{i + 1}</span>
          <span className="preview-line-text">{line || ' '}</span>
        </div>
      ))}
      {truncated && (
        <div className="preview-line-truncated">… 内容过长,仅显示前 {MAX_PREVIEW_LINES} 行</div>
      )}
    </div>
  );
}

/** 文本文件预览弹层:md 渲染、其余纯文本带行号;支持「已读好的内容」直显模式 */
export function TextPreview({ title, path, onRead, content, truncated, onClose }: TextPreviewProps) {
  const [state, setState] = useState<
    { status: 'loading' } | { status: 'error' } | { status: 'ok'; content: string }
  >(() => (content !== undefined ? { status: 'ok', content } : { status: 'loading' }));
  /* onRead 由父组件每次渲染重建,用 ref 避免触发重复读取 */
  const readRef = useRef(onRead);
  readRef.current = onRead;

  useEffect(() => {
    if (content !== undefined) return; // 已有内容,直接渲染
    let cancelled = false;
    setState({ status: 'loading' });
    readRef.current?.(path || '').then((got) => {
      if (cancelled) return;
      setState(got === null || got === undefined ? { status: 'error' } : { status: 'ok', content: got });
    }).catch(() => {
      if (!cancelled) setState({ status: 'error' });
    });
    return () => {
      cancelled = true;
    };
  }, [path, content]);

  /* Esc 关闭 */
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose]);

  const isMd = isMarkdownFile(title);
  const blocks = useMemo(
    () => (state.status === 'ok' && isMd ? markdownToBlocks(state.content) : null),
    [state, isMd]
  );

  return (
    <Portal>
      <div className="overlay" onClick={onClose}>
        <div className="dialog text-preview" onClick={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <span className="text-preview-title">📄 {title}</span>
          <div className="spacer"></div>
          <button className="icon-btn" aria-label="关闭预览" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body text-preview-body scroll">
          {truncated && <div className="set-hint">内容过长,仅展示部分(完整内容可用默认程序打开)</div>}
          {state.status === 'loading' && <div className="text-preview-state">加载中…</div>}
          {state.status === 'error' && <div className="text-preview-state">无法读取该文件</div>}
          {state.status === 'ok' &&
            (isMd && blocks ? (
              <div className="md-body">
                {blocks.map((b, i) => (
                  <MdBlockView key={i} block={b} pk={`md${i}`} />
                ))}
              </div>
            ) : (
              <LinesView content={state.content} />
            ))}
        </div>
        </div>
      </div>
    </Portal>
  );
}
