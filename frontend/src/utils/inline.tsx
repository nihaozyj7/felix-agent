import type { ReactNode } from 'react';

/**
 * 行内 Markdown 渲染:解析 **加粗**、*斜体*、`行内代码`、[链接](url)。
 * 解析顺序:加粗 → 行内代码 → 链接 → 斜体(正则按优先级排列)。
 */
const TOKEN_RE = /(\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|\*[^*\n]+\*)/g;
const LINK_RE = /^\[([^\]]+)\]\(([^)]+)\)$/;

export function renderInline(text: string, keyPrefix: string): ReactNode[] {
  const parts: ReactNode[] = [];
  let last = 0;
  let i = 0;
  let m: RegExpExecArray | null;

  TOKEN_RE.lastIndex = 0;
  while ((m = TOKEN_RE.exec(text)) !== null) {
    if (m.index > last) {
      parts.push(text.slice(last, m.index));
    }
    const token = m[0];
    const k = `${keyPrefix}-${i++}`;

    if (token.startsWith('**')) {
      parts.push(<strong key={k}>{token.slice(2, -2)}</strong>);
    } else if (token.startsWith('`')) {
      parts.push(
        <code key={k} className="inline">
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith('[')) {
      const lm = LINK_RE.exec(token);
      if (lm) {
        const [, label, href] = lm;
        parts.push(
          <a
            key={k}
            href={href}
            onClick={(e) => {
              e.preventDefault();
              window.runtime?.BrowserOpenURL?.(href);
            }}
          >
            {label}
          </a>
        );
      } else {
        parts.push(token);
      }
    } else if (token.startsWith('*')) {
      parts.push(<em key={k}>{token.slice(1, -1)}</em>);
    } else {
      parts.push(token);
    }
    last = m.index + token.length;
  }
  if (last < text.length) {
    parts.push(text.slice(last));
  }
  return parts;
}
