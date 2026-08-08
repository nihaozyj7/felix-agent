import type { ReactNode } from 'react';

/**
 * 行内 Markdown 渲染:解析 **加粗**、*斜体*、`行内代码`、[链接](url)。
 * 解析顺序:加粗 → 行内代码 → 链接 → 斜体(正则按优先级排列)。
 *
 * 除 markdown 链接外,还识别普通文本中的:
 *   - 裸 URL(http/https)→ 点击用系统浏览器打开
 *   - 绝对路径(Windows 盘符 / UNC / unix)→ 点击回调 onOpenPath
 *     (由上层决定:目录开资源管理器、文本弹预览、exe 二次确认、其他默认程序)
 */
const TOKEN_RE = /(\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|\*[^*\n]+\*)/g;
const LINK_RE = /^\[([^\]]+)\]\(([^)]+)\)$/;

// 普通文本中的链接/路径(URL 优先;路径识别 Windows 盘符/UNC/unix 绝对路径)
const PLAIN_RE = /(https?:\/\/[^\s<>"')\]},;!?。，；、]*|[A-Za-z]:[\\/][^\s<>"'|，。；、]*|\\\\[^\\\s]+\\[^\s<>"'|，。；、]*|\/(?![\s/])[^\s<>"'|，。；、]*)/g;

// 剥离路径尾部常见标点(,。;、!?) 与引号/括号,保留路径本体
function stripTrailing(s: string): string {
  return s.replace(/[)\]}>"'，。；、,;!?]+$/, '');
}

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

/** 渲染不含 markdown 语法的普通文本:识别裸 URL(浏览器)与绝对路径(onOpenPath) */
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
    const raw = m[0];
    const token = stripTrailing(raw);
    const k = `${keyPrefix}p${i++}`;
    if (token) {
      if (/^https?:\/\//i.test(token)) {
        parts.push(
          <a
            key={k}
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
      } else if (onOpenPath) {
        parts.push(
          <a
            key={k}
            href="#"
            className="path-link"
            title="点击打开"
            onClick={(e) => {
              e.preventDefault();
              onOpenPath(token);
            }}
          >
            {token}
          </a>
        );
      } else {
        parts.push(token);
      }
    }
    last = m.index + raw.length; // 用 raw 长度保留被剥掉的尾部标点
  }
  if (last < text.length) {
    parts.push(text.slice(last));
  }
  return parts;
}
