import { useEffect, useMemo, useRef, useState } from 'react';
import type { MouseEvent as ReactMouseEvent } from 'react';
import { copyText } from '../utils/clipboard';

interface CodeBlockProps {
  code: string;
  lang?: string;
  /** 是否正在流式生成(生成期间自动滚动到底部) */
  streaming?: boolean;
}

/** 代码块:完整渲染,超高自动滚动 */
export function CodeBlock({ code, lang, streaming }: CodeBlockProps) {
  const linesArr = useMemo(() => code.split('\n'), [code]);
  const lines = linesArr.length;
  const chars = code.length;
  const [copied, setCopied] = useState(false);
  const bodyRef = useRef<HTMLDivElement>(null);

  /* 生成期间自动滚动到底部,始终能看到最新输出的行 */
  useEffect(() => {
    if (streaming && bodyRef.current) {
      bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
    }
  }, [code, streaming]);

  const handleCopy = (e: ReactMouseEvent) => {
    e.stopPropagation();
    copyText(code)
      .then(() => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      })
      .catch(() => undefined);
  };

  const codeLineViews = linesArr.map((ln, i) => (
    <div className="code-line" key={i}>
      <span className="ln">{i + 1}</span>
      <span className="lc">{ln || ' '}</span>
    </div>
  ));

  return (
    <figure className="codeblock">
      <figcaption className="code-head">
        <span className="code-lang">{lang || 'code'}</span>
        <span className="code-meta">
          {lines} 行 · {chars} 字
        </span>
        <span className="code-head-spacer" />
        {!streaming && (
          <button className={`code-copy ${copied ? 'copied' : ''}`} onClick={handleCopy} title="复制代码" aria-label="复制代码">
            {copied ? '已复制' : '复制'}
          </button>
        )}
      </figcaption>
      <div className="code-body" ref={bodyRef}>
        {codeLineViews}
      </div>
    </figure>
  );
}
