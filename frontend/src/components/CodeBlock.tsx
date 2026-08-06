import { useMemo, useState } from 'react';
import type { MouseEvent as ReactMouseEvent } from 'react';
import { copyText } from '../utils/clipboard';
import { CloseIcon, RunIcon } from './icons';

interface CodeBlockProps {
  code: string;
  lang?: string;
  /** 是否正在流式生成(生成期间自动滚动到底部,不弹窗) */
  streaming?: boolean;
}

/** 内联内容区默认显示的最大行数 */
const MAX_INLINE_LINES = 5;

/** 是否为 HTML 代码块(可提供预览) */
const isHtmlLang = (lang?: string) => {
  const l = (lang || '').trim().toLowerCase();
  return l === 'html' || l === 'htm';
};

/** 代码块:完整渲染,默认 5 行高度;超高时悬停变暗引导、点击弹出完整代码 */
export function CodeBlock({ code, lang, streaming }: CodeBlockProps) {
  const linesArr = useMemo(() => code.split('\n'), [code]);
  const lines = linesArr.length;
  const chars = code.length;
  const [viewerOpen, setViewerOpen] = useState(false);
  const [previewOpen, setPreviewOpen] = useState(false);
  const [copied, setCopied] = useState(false);

  /* 超过 5 行视为折叠:悬停引导 + 点击弹窗 */
  const collapsible = lines > MAX_INLINE_LINES;
  const showGuide = collapsible && !streaming;

  const handleCopy = (e: ReactMouseEvent) => {
    e.stopPropagation();
    copyText(code)
      .then(() => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      })
      .catch(() => undefined);
  };

  const handleRun = (e: ReactMouseEvent) => {
    e.stopPropagation();
    setPreviewOpen(true);
  };

  const handleBodyClick = () => {
    if (showGuide) setViewerOpen(true);
  };

  const codeLineViews = linesArr.map((ln, i) => (
    <div className="code-line" key={i}>
      <span className="ln">{i + 1}</span>
      <span className="lc">{ln || ' '}</span>
    </div>
  ));

  return (
    <>
      <figure className="codeblock">
        <figcaption className="code-head">
          <span className="code-lang">{lang || 'code'}</span>
          <span className="code-meta">
            {lines} 行 · {chars} 字
          </span>
          <span className="code-head-spacer" />
          {!streaming && isHtmlLang(lang) && (
            <button className="code-copy" onClick={handleRun} title="运行并预览 HTML" aria-label="运行并预览 HTML">
              <RunIcon />
              运行
            </button>
          )}
          {!streaming && (
            <button className={`code-copy ${copied ? 'copied' : ''}`} onClick={handleCopy} title="复制代码" aria-label="复制代码">
              {copied ? '已复制' : '复制'}
            </button>
          )}
        </figcaption>
        <div
          className={`code-body ${showGuide ? 'collapsible' : ''}`}
          onClick={handleBodyClick}
          title={showGuide ? '点击查看完整代码' : undefined}
        >
          <div className="code-scroll">{codeLineViews}</div>
          {showGuide && (
            <div className="code-guide">
              <span>点击查看完整代码 · 共 {lines} 行</span>
            </div>
          )}
        </div>
      </figure>

      {viewerOpen && (
        <div className="overlay" onClick={() => setViewerOpen(false)}>
          <div className="dialog code-viewer" onClick={(e) => e.stopPropagation()}>
            <div className="dialog-head">
              <span>
                {lang || 'code'} · {lines} 行 · {chars} 字
              </span>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                {isHtmlLang(lang) && (
                  <button className="code-copy" onClick={handleRun} title="运行并预览 HTML" aria-label="运行并预览 HTML">
                    <RunIcon />
                    运行
                  </button>
                )}
                <button className={`code-copy ${copied ? 'copied' : ''}`} onClick={handleCopy} title="复制代码" aria-label="复制代码">
                  {copied ? '已复制' : '复制'}
                </button>
                <button className="icon-btn" aria-label="关闭" onClick={() => setViewerOpen(false)}>
                  <CloseIcon />
                </button>
              </div>
            </div>
            <div className="code-viewer-body scroll">{codeLineViews}</div>
          </div>
        </div>
      )}

      {previewOpen && (
        <div className="overlay html-preview-overlay" onClick={() => setPreviewOpen(false)}>
          <div className="html-preview" onClick={(e) => e.stopPropagation()}>
            <div className="html-preview-head">
              <span>HTML 预览</span>
              <div className="spacer"></div>
              <button className="icon-btn" aria-label="关闭预览" onClick={() => setPreviewOpen(false)}>
                <CloseIcon />
              </button>
            </div>
            <iframe
              className="html-preview-frame"
              sandbox="allow-scripts allow-modals"
              srcDoc={code}
              title="HTML 预览"
            />
          </div>
        </div>
      )}
    </>
  );
}
