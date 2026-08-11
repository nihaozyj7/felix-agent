import type { Block } from '../types';
import { stripToolTokens } from './toolTokens';

/**
 * Markdown → Block[] 解析(供模型回复渲染):
 * 支持标题(# 至 ######)、分割线(--- 或 *** 或 ___)、代码块(```)、引用(>)、
 * 列表(- / 数字)、普通段落;行内样式(加粗/斜体/行内代码/链接)由
 * renderInline(utils/inline.tsx)在渲染层解析。
 *
 * 表格结构判断会对每行先剥离内联工具占位符(\\u0001tool:…\\u0001):agent 模式下
 * 工具条锚点常落在表格第一行之前或行内,若不剥离,控制字符会破坏
 * /^\s*\|.*\|\s*$/ 的匹配,导致整张表格退化为普通段落。剥离只用于"判断行形
 * 态",单元格内容仍保留原始行(含占位符),渲染层会把占位符替换为内联工具条。
 */
export function markdownToBlocks(md: string): Block[] {
  const lines = md.split('\n');
  const blocks: Block[] = [];
  let i = 0;

  /* 每行在 md 中的起始字符偏移(行尾含换行符);用于给每个块标注 start,
   * 供展示附件按锚点插入正文对应位置 */
  const lineStarts: number[] = [];
  {
    let p = 0;
    for (const l of lines) {
      lineStarts.push(p);
      p += l.length + 1;
    }
  }

  while (i < lines.length) {
    const line = lines[i];
    const start = lineStarts[i];

    // 代码块
    if (line.trimStart().startsWith('```')) {
      const lang = line.trim().replace(/^```/, '').trim();
      const buf: string[] = [];
      i++;
      while (i < lines.length && !lines[i].trimStart().startsWith('```')) {
        buf.push(lines[i]);
        i++;
      }
      i++; // 跳过结束标记
      blocks.push({ type: 'code', lang: lang || undefined, text: buf.join('\n'), start });
      continue;
    }

    // 标题 # 至 ######(1-4 级)
    const heading = /^(#{1,6})\s+(.*)$/.exec(line);
    if (heading) {
      const headingTypes = ['h1', 'h2', 'h3', 'h4'] as const;
      const ht = headingTypes[Math.min(heading[1].length, 4) - 1];
      blocks.push({ type: ht, text: heading[2].trim(), start });
      i++;
      continue;
    }

    // 分割线 --- / *** / ___
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      blocks.push({ type: 'hr', start });
      i++;
      continue;
    }

    // 引用
    if (line.startsWith('>')) {
      const buf: string[] = [];
      while (i < lines.length && lines[i].startsWith('>')) {
        buf.push(lines[i].replace(/^>\s?/, ''));
        i++;
      }
      blocks.push({ type: 'quote', text: buf.join('\n'), start });
      continue;
    }

    // 表格(表头行 + 分隔行 + 数据行,需在段落判断之前)。
    // 结构判断先剥离内联工具占位符,避免锚点控制字符破坏行形态判断;
    // 单元格内容保留原行(含占位符),渲染时替换为内联工具条。
    if (
      /^\s*\|.*\|\s*$/.test(stripToolLine(line)) &&
      i + 1 < lines.length &&
      /^\s*\|[\s:|-]+\|\s*$/.test(stripToolLine(lines[i + 1]))
    ) {
      const splitRow = (l: string) =>
        l
          .trim()
          .replace(/^\|/, '')
          .replace(/\|$/, '')
          .split('|')
          .map((c) => c.trim().replace(/\\\|/g, '|'));
      const headers = splitRow(line);
      i += 2; // 跳过表头与分隔行
      const rows: string[][] = [];
      while (i < lines.length && /^\s*\|.*\|\s*$/.test(stripToolLine(lines[i]))) {
        rows.push(splitRow(lines[i]));
        i++;
      }
      blocks.push({ type: 'table', headers, rows, start });
      continue;
    }

    // 列表
    if (/^\s*[-*]\s+/.test(line) || /^\s*\d+[.)]\s+/.test(line)) {
      const items: string[] = [];
      while (
        i < lines.length &&
        (/^\s*[-*]\s+/.test(lines[i]) || /^\s*\d+[.)]\s+/.test(lines[i]))
      ) {
        items.push(lines[i].replace(/^\s*[-*]\s+/, '').replace(/^\s*\d+[.)]\s+/, ''));
        i++;
      }
      blocks.push({ type: 'ul', items, start });
      continue;
    }

    // 普通段落(遇到空行或新结构行结束)
    if (line.trim() !== '') {
      const buf: string[] = [line.trim()];
      i++;
      while (
        i < lines.length &&
        lines[i].trim() !== '' &&
        !lines[i].trimStart().startsWith('```') &&
        !/^#{1,6}\s+/.test(lines[i]) &&
        !/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(lines[i]) &&
        !lines[i].startsWith('>') &&
        !/^\s*[-*]\s+/.test(lines[i]) &&
        !/^\s*\d+[.)]\s+/.test(lines[i])
      ) {
        buf.push(lines[i].trim());
        i++;
      }
      blocks.push({ type: 'p', text: buf.join('\n'), start });
      continue;
    }

    i++;
  }

  return blocks.length ? blocks : [{ type: 'p', text: md, start: 0 }];
}

/** 剥离行内工具占位符后再做结构判断(仅表格检测使用) */
function stripToolLine(l: string): string {
  return stripToolTokens(l);
}

/** Block[] → 纯文本(用于把历史消息发给模型) */
export function blocksToText(blocks: Block[]): string {
  return blocks
    .map((b) => {
      switch (b.type) {
        case 'p':
          return b.text;
        case 'h1':
        case 'h2':
        case 'h3':
        case 'h4':
          return b.text;
        case 'hr':
          return '---';
        case 'ul':
          return b.items.map((it) => `- ${it}`).join('\n');
        case 'quote':
          return b.text;
        case 'code':
          return '```\n' + b.text + '\n```';
        case 'table':
          return [b.headers.join(' | '), b.headers.map(() => '---').join(' | '), ...b.rows.map((r) => r.join(' | '))].join('\n');
        default:
          return '';
      }
    })
    .join('\n');
}
