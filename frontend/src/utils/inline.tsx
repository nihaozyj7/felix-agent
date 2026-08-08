import type { ReactNode } from 'react';
import type { PathInspect } from '../types';

/**
 * 行内 Markdown 渲染:解析 **加粗**、*斜体*、`行内代码`、[链接](url)。
 * 解析顺序:加粗 → 行内代码 → 链接 → 斜体(正则按优先级排列)。
 *
 * 除 markdown 链接外,还识别普通文本中的:
 *   - 裸 URL(http/https)→ 点击用系统浏览器打开
 *   - 路径候选(Windows 盘符 / UNC / unix 多段 / ./相对 / 带扩展名文件名)
 *     → 交给上层 PathState 验证:只有真实存在(或工作区匹配成功)才渲染为
 *       可点击链接,点击用解析后的绝对路径;不存在/未验证时显示为纯文本,
 *       避免把 "/可选功能（按需加）" 之类的普通文本误当作路径。
 */
const TOKEN_RE = /(\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|\*[^*\n]+\*)/g;
const LINK_RE = /^\[([^\]]+)\]\(([^)]+)\)$/;

/**
 * 路径候选识别(Windows 平台特性,按优先级):
 *   1. URL
 *   2. Windows 盘符绝对路径:C:\... 或 C:/...(盘符后必须紧跟 \ 或 /)
 *   3. UNC:\\server\share\...
 *   4. unix 风格多段绝对路径:/a/b(至少两段,避免 "/可选功能" 单段误判)
 *   5. unix 单段带扩展名:/main.go
 *   6. ./ 或 ../ 相对路径(工作区匹配)
 *   7. 相对多段或单文件名且末段带扩展名:src/main.go、main.go、飞机大战/game.js
 *      (文件名部分至少一个字符,扩展名须含字母——排除 "3.14"、"v1.2"、
 *      "第1.2" 等纯数字扩展名/版本号;中文段允许,中文标点/括号一律切断)
 */
/* 注意:unix 多段分支的段内字符类排除 "/",避免 C* 与 (\/(C+))+ 歧义导致
 * 长路径(Go/Rust 深依赖 20+ 段)指数回溯卡死主线程。 */
const PLAIN_RE =
  /(https?:\/\/[^\s<>"')\]},;!?。，；、（）]*|[A-Za-z]:[\\/][^\s<>"'|，。；、（）]*|\\\\[^\\\s]+\\[^\s<>"'|，。；、（）]*|\/[^\/\s<>"'|，。；、（）]*(?:\/[^\s<>"'|，。；、（）]+)+|\/[^\s<>"'|，。；、（）]*\.[A-Za-z0-9]*[A-Za-z][A-Za-z0-9]*|\.{1,2}\/[^\s<>"'|，。；、（）]+|[A-Za-z0-9_\-\u4e00-\u9fff]+(?:\/[A-Za-z0-9_\-\u4e00-\u9fff]+)*\.[A-Za-z0-9]*[A-Za-z][A-Za-z0-9]*)/g;

// 剥离路径尾部常见标点与括号,保留路径本体
function stripTrailing(s: string): string {
  return s.replace(/[)\]}>"'，。；、（）,;!?]+$/, '');
}

/** 路径验证状态(由上层维护):get 返回已验证结果,request 上报待验证候选 */
export interface PathState {
  /** 候选 → 验证结果;undefined = 尚未验证(渲染为纯文本,不显示链接) */
  get(token: string): PathInspect | undefined;
  /** 上报候选,上层异步验证(验证通过后触发重渲染,再显示为链接) */
  request(token: string): void;
}

export function renderInline(
  text: string,
  keyPrefix: string,
  onOpenPath?: (path: string) => void,
  pathState?: PathState
): ReactNode[] {
  const parts: ReactNode[] = [];
  let last = 0;
  let i = 0;
  let m: RegExpExecArray | null;

  TOKEN_RE.lastIndex = 0;
  while ((m = TOKEN_RE.exec(text)) !== null) {
    if (m.index > last) {
      parts.push(...renderPlain(text.slice(last, m.index), `${keyPrefix}-x${i}-`, onOpenPath, pathState));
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
    parts.push(...renderPlain(text.slice(last), `${keyPrefix}-y`, onOpenPath, pathState));
  }
  return parts;
}

/** 渲染不含 markdown 语法的普通文本:识别裸 URL 与路径候选(onOpenPath + pathState) */
function renderPlain(
  text: string,
  keyPrefix: string,
  onOpenPath?: (p: string) => void,
  pathState?: PathState
): ReactNode[] {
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
      } else if (onOpenPath && pathState) {
        /* 路径候选:验证通过才显示链接(点击用解析后的绝对路径) */
        const info = pathState.get(token);
        if (info?.exists) {
          parts.push(
            <a
              key={k}
              href="#"
              className="path-link"
              title={info.resolved ? `点击打开: ${info.resolved}` : '点击打开'}
              onClick={(e) => {
                e.preventDefault();
                onOpenPath(info.resolved || token);
              }}
            >
              {token}
            </a>
          );
        } else {
          /* 未验证或不存在:先渲染纯文本,未验证的上报待验证 */
          if (!info) pathState.request(token);
          parts.push(token);
        }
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
