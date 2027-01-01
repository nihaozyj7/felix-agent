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
    // 与 GFM 一致:表头/数据行的首尾 `|` 均可省略(模型常输出 `a | b` 形态,
    // 流式播放时行尾 `|` 也可能尚未播出),判定以「下一行是分隔行」为准;
    // 数据行行尾的 `|` 同样可选。
    if (isTableStart(lines, i)) {
      const headers = splitTableRow(line);
      /* 数据行按表头列数补齐(缺的列补空单元格):列数写少的行也能正常进表格,
       * 多出来的单元格保留不截断,避免丢内容 */
      const cols = headers.length;
      const normalize = (cells: string[]) =>
        cells.length >= cols ? cells : [...cells, ...new Array(cols - cells.length).fill('')];
      i += 2; // 跳过表头与分隔行
      const rows: string[][] = [];
      while (i < lines.length && isTableDataRow(lines[i])) {
        rows.push(normalize(splitTableRow(lines[i])));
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
        !/^\s*\d+[.)]\s+/.test(lines[i]) &&
        // 段落紧跟表格(中间无空行)时必须让出:否则整张表格会被吞进段落,
        // 表现为表格渲染失效、原文 `| ... |` 直接显示
        !isTableStart(lines, i)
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

/** 转义竖线的占位字符(私用区字符,正常文本不会出现) */
const ESC_PIPE = '\uE000';

/** 拆分表格行:去掉首尾 `|`(可省略)并按未转义的 `|` 切单元格。
 * 先把 `\|` 换成占位符再切分,避免 `a \| b` 被误切成两个单元格。 */
function splitTableRow(l: string): string[] {
  return l
    .trim()
    .replace(/\\\|/g, ESC_PIPE)
    .replace(/^\|/, '')
    .replace(/\|$/, '')
    .split('|')
    .map((c) => c.trim().split(ESC_PIPE).join('|'));
}

/** 拆分表格分隔行的单元格;不是分隔行时返回 null(如 `---` 分割线只有 1 列) */
function splitTableDelimiter(rawLine: string): string[] | null {
  const t = stripToolLine(rawLine).trim();
  if (!t.includes('-')) return null;
  const cells = t
    .replace(/^\|/, '')
    .replace(/\|$/, '')
    .split('|');
  if (cells.length === 0) return null;
  return cells.every((c) => /^\s*:?-+:?\s*$/.test(c)) ? cells : null;
}

/** 是否显式带竖线(行首或行尾有 `|`):单列表格必须靠它区分「普通文本 + 分割行」 */
function hasPipeMark(t: string): boolean {
  return t.startsWith('|') || t.endsWith('|');
}

/** 是否表格表头候选行:含未转义竖线,且能切出「≥2 个单元格」或「单列但显式带竖线」。
 * 单列表格(`| 项目 |` / `| --- |` 形态)是模型常见输出,旧实现要求 ≥2 格,于是
 * 整张表退化为原文段落;但单列判定必须要求显式竖线,否则 `文本\n---`
 * (setext 标题 / 分割线)会被误判成表格。 */
function isTableHeaderCandidate(rawLine: string): boolean {
  const t = stripToolLine(rawLine).trim();
  if (!t.includes('|') || t.startsWith('```')) return false;
  const cells = splitTableRow(t);
  return cells.length >= 2 || (cells.length === 1 && hasPipeMark(t));
}

/** 是否为表格起点:当前行像表头,且下一行是分隔行。
 * 列数一致是 GFM 的要求(也能防止 `a | b` 后紧跟 `---` 分割线时误判成表格);
 * 但模型的列数常有小误差(表头 3 列、分隔行 2 列),两边都 ≥2 时仍按表头列数成表,
 * 比整张表退化成原文更符合预期。 */
function isTableStart(lines: string[], i: number): boolean {
  if (i + 1 >= lines.length) return false;
  if (!isTableHeaderCandidate(lines[i])) return false;
  const headerT = stripToolLine(lines[i]).trim();
  const delim = splitTableDelimiter(lines[i + 1]);
  if (!delim) return false;
  const headerLen = splitTableRow(headerT).length;
  if (delim.length === headerLen) {
    /* 单列表格要求表头与分隔行都显式带竖线(否则与 setext 标题冲突) */
    if (headerLen >= 2) return true;
    return hasPipeMark(headerT) && hasPipeMark(stripToolLine(lines[i + 1]).trim());
  }
  return headerLen >= 2 && delim.length >= 2;
}

/** 是否表格数据行:含 `|` 且能切出「≥2 个单元格」或「单列但显式带竖线」。
 * 数据行的列数不要求与表头一致(缺的列渲染时补空),否则列数写少的行会
 * 直接掉出表格、以 `| ... |` 原文显示在表头下面。
 * 再次出现的分隔行(`|---|`)按表格结束处理,不当作数据行。 */
function isTableDataRow(rawLine: string): boolean {
  const t = stripToolLine(rawLine).trim();
  if (!t.includes('|') || t.startsWith('```')) return false;
  if (splitTableDelimiter(t)) return false;
  const cells = splitTableRow(t);
  return cells.length >= 2 || (cells.length === 1 && hasPipeMark(t));
}

/**
 * 增量 markdown 解析缓存:流式打字机播放期间复用前面已稳定的块。
 * 播放视图的文本是「前缀单调增长」(每帧只在末尾追加已播字符),追加内容只会
 * 改变最后一个块(段落/代码块/表格在追加行时扩展,或在其后新开块),前面的块
 * 内容与对象引用均可复用——配合 v-for 的稳定 key,Vue 跳过前面块的重渲染,
 * 避免代码块/表格/多段落文本在流式期间逐帧全量重解析 + 重渲染。
 */
export interface MarkdownParseCache {
  md: string;
  blocks: Block[];
}

export function markdownToBlocksIncremental(
  md: string,
  cache: MarkdownParseCache | null
): { blocks: Block[]; cache: MarkdownParseCache } {
  // 文本未变化:直接复用上次的块(对象引用不变)
  if (cache && cache.md === md) return { blocks: cache.blocks, cache };

  // 前缀增长且存在可复用的「已完成块」:只从最后一个块的起点重解析尾部,
  // 前面的块对象原样复用(引用稳定,跳过重渲染)。
  // 注意:仅当最后一个块不是「从 0 开始的唯一块」时才有收益——那种情况下
  // 尾部即全文,退化为全量解析(单段落纯文本的常见形态)。
  if (
    cache &&
    cache.blocks.length > 0 &&
    md.startsWith(cache.md) &&
    (cache.blocks.length > 1 || (cache.blocks[0].start ?? 0) > 0)
  ) {
    const last = cache.blocks[cache.blocks.length - 1];
    const lastStart = last.start ?? 0;
    const tailBlocks = markdownToBlocks(md.slice(lastStart)).map((b) => ({
      ...b,
      start: (b.start ?? 0) + lastStart,
    }));
    const blocks = [...cache.blocks.slice(0, -1), ...tailBlocks];
    return { blocks, cache: { md, blocks } };
  }

  const blocks = markdownToBlocks(md);
  return { blocks, cache: { md, blocks } };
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
