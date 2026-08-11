import type { ReactNode } from 'react';

/**
 * 行内 Markdown 渲染:解析 **加粗**、*斜体*、`行内代码`、[链接](url)。
 * 解析顺序:加粗 → 行内代码 → 链接 → 斜体(正则按优先级排列)。
 *
 * 除 markdown 链接外,还识别普通文本中的裸 URL(http/https):
 * 点击用系统浏览器打开。
 *
 * 注:曾经尝试过自动识别文本中的路径(盘符/UNC/unix/相对/文件名)并渲染为
 * 可点击链接,但误判率高(中文文本中的 "/xxx"、版本号、列表符号等),已整体
 * 移除——现在普通文本一律按纯文本渲染,不再识别路径。
 */
const TOKEN_RE = /(\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|\*[^*\n]+\*)/g;
const LINK_RE = /^\[([^\]]+)\]\(([^)]+)\)$/;

// 普通文本中的裸 URL
const PLAIN_RE = /(https?:\/\/[^\s<>"')\]},;!?。，；、]*)/g;

export function renderInline(text: string, keyPrefix: string, onOpenPath?: (path: string) => void): ReactNode[] {
  const parts: ReactNode[] = [];
  let last = 0;
  let i = 0;
  let m: RegExpExecArray | null;

  TOKEN_RE.lastIndex = 0;
  while ((m = TOKEN_RE.exec(text)) !== null) {
    if (m.index > last) {
      parts.push(...renderPlain(text.slice(last, m.index), `${keyPrefix}-x${i}-`, onOpenPath));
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
              if (/^https?:\/\//i.test(href)) {
                window.runtime?.BrowserOpenURL?.(href);
              } else {
                onOpenPath?.(href);
              }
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
    parts.push(...renderPlain(text.slice(last), `${keyPrefix}-y`, onOpenPath));
  }
  return parts;
}

/** 渲染不含 markdown 语法的普通文本:仅识别裸 URL(其余一律纯文本) */
function renderPlain(text: string, keyPrefix: string, onOpenPath?: (p: string) => void): ReactNode[] {
  const parts: ReactNode[] = [];
  let last = 0;
  let i = 0;
  let m: RegExpExecArray | null;
  PLAIN_RE.lastIndex = 0;
  while ((m = PLAIN_RE.exec(text)) !== null) {
    if (m.index > last) {
      parts.push(text.slice(last, m.index));
    }
    const token = m[0];
    parts.push(
      <a
        key={`${keyPrefix}p${i++}`}
        href={token}
        className="link"
        onClick={(e) => {
          e.preventDefault();
          window.runtime?.BrowserOpenURL?.(token);
        }}
      >
        {token}
      </a>
    );
    last = m.index + token.length;
  }
  if (last < text.length) {
    parts.push(text.slice(last));
  }
  return parts;
}
