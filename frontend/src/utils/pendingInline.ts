/**
 * 播放中的行内标记隐藏(逐字符流式播放的配套处理)
 *
 * 按批揭示时,切点总落在句末标点或空白处,天然不会把一个行内标记切成两半;
 * 改成逐字符推进后,播放位置必然经常停在 `**加粗**` / `` `代码` `` / `[链接](url)`
 * 的中间,此时 `utils/inline.ts` 的 TOKEN_RE 匹配不到成对标记,界面上就会露出
 * 裸的 `**`、`` ` ``、`[` 闪一下。
 *
 * 处理方式:只把「尚未闭合的那些标记符号本身」从显示文本里删掉(内容是纯文本
 * 照常浮现),标记闭合后自然重新渲染成对应样式。不采用「截断到标记起点」的做法——
 * 那会让整段内容先消失再突然出现,比露出符号更刺眼。
 */

/** 剥掉显示文本里未闭合的行内标记符号(只用于正在播放的最后一段) */
export function hidePendingMarks(text: string): string {
  if (!text) return text;
  if (!/[*`[]/.test(text)) return text;
  let out = removePendingBold(text);
  out = removePendingTick(out);
  out = removePendingLink(out);
  return out;
}

/** 未配对的 `**`(粗体开标记或半截闭标记)删掉 */
function removePendingBold(text: string): string {
  const pos: number[] = [];
  for (let i = 0; i + 1 < text.length; i++) {
    if (text[i] === '*' && text[i + 1] === '*') {
      pos.push(i);
      i++; // 跳过第二个星号
    }
  }
  if (pos.length === 0 || pos.length % 2 === 0) return text;
  const open = pos[pos.length - 1];
  /* 标记不跨行(与 TOKEN_RE 的 `[^*\n]+` 一致):未配对标记后面已经换行时
   * 它不可能再闭合,按普通文本处理,不要吞掉整段内容 */
  if (text.slice(open).includes('\n')) return text;
  return text.slice(0, open) + text.slice(open + 2);
}

/** 未配对的行内代码反引号删掉(代码围栏行与其内部跳过,那里不参与行内解析) */
function removePendingTick(text: string): string {
  const lines = text.split('\n');
  let inFence = false;
  for (let li = 0; li < lines.length; li++) {
    const line = lines[li];
    if (line.trimStart().startsWith('```')) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    let open = -1;
    for (let i = 0; i < line.length; i++) {
      if (line[i] !== '`') continue;
      open = open < 0 ? i : -1;
    }
    /* 行内代码不允许跨行:只有最后一行遗留的未配对反引号才需要隐藏 */
    if (open >= 0 && li === lines.length - 1) {
      lines[li] = line.slice(0, open) + line.slice(open + 1);
    }
  }
  return lines.join('\n');
}

/** 未闭合的链接标记删掉:`[标签` → `标签`,`[标签](` / `[标签](url` → `标签` */
function removePendingLink(text: string): string {
  const open = text.lastIndexOf('[');
  if (open < 0) return text;
  const rest = text.slice(open);
  /* 已经换行 → 不可能是这个标记的延续,当普通文本 */
  if (rest.includes('\n')) return text;
  const close = rest.indexOf(']');
  if (close < 0) return text.slice(0, open) + rest.slice(1);
  /* 有 `]` 但不是 `](`:不是链接语法(如 `arr[0]`),原样保留 */
  if (rest[close + 1] !== '(') return text;
  /* 括号已闭合 → 是完整的链接,原样保留 */
  if (rest.indexOf(')', close + 2) >= 0) return text;
  /* `](` 之后是未完成的 URL:把 `[` 与 `](url` 一起去掉,只留标签文本 */
  return text.slice(0, open) + rest.slice(1, close);
}
