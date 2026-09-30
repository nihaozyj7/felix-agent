/**
 * 「一段一段出现」的切分(播放分批边界)
 *
 * AI 回复按句子/短句分批出现,而不是逐字打字机。本模块把正文/思考文本切成若干
 * 「批」:优先在句末标点与换行处切;短句级标点(逗号/顿号/冒号)累计到一定长度后
 * 也作为软切点,粒度更细腻且有节奏;超长无标点片段再由 maxLen 兜底,避免一次吐出
 * 过长内容。
 *
 * 文本是流式累积的(只追加),因此按「已扫描位置」增量扫描,只为新增部分找切点。
 */

/** 硬切点:句末标点与换行(其后即一批结束) */
const HARD = '。！？；!?;\n…';
/** 软切点:短句级标点(与上一批间隔不足 SOFT_MIN 时不切,避免碎成半句) */
const SOFT = '，、,：:—';
/** 软切点最小间隔(字符) */
const SOFT_MIN = 14;
/** 一批的最大长度(无标点长片段兜底) */
const MAX_BATCH = 100;

/**
 * 从 text 的 scanned 位置继续扫描,把新的批边界追加进 stops(升序,元素为「批结束的
 * 字符偏移」,即已含该字符),返回新的已扫描位置。
 */
export function scanBatchStops(
  text: string,
  scanned: number,
  stops: number[],
  maxLen = MAX_BATCH
): number {
  const n = text.length;
  let i = Math.max(0, Math.min(scanned, n));
  let last = stops.length > 0 ? stops[stops.length - 1] : 0;
  while (i < n) {
    const c = text[i];
    let boundary = false;
    if (HARD.includes(c)) boundary = true;
    /* 英文句号只在「其后是空白/结束」时切,避免小数、域名、缩写被切开 */
    else if (c === '.' && (i + 1 >= n || /\s/.test(text[i + 1]))) boundary = true;
    else if (SOFT.includes(c) && i + 1 - last >= SOFT_MIN) boundary = true;
    if (boundary) {
      stops.push(i + 1);
      last = i + 1;
      i++;
      continue;
    }
    if (i + 1 - last >= maxLen) {
      /* 超长无标点片段:优先在空白处切,否则硬切;
       * 已到缓冲末尾则先不切,等更多内容到达(避免半截字抖动) */
      let cut = -1;
      for (let k = i; k < Math.min(n, i + 11); k++) {
        if (text[k] === ' ' || text[k] === '\t') {
          cut = k + 1;
          break;
        }
      }
      if (cut < 0) {
        if (i + 1 < n) cut = i + 1;
        else break;
      }
      stops.push(cut);
      last = cut;
      i = cut;
      continue;
    }
    i++;
  }
  return i;
}

/** 取 stops 中第一个大于 cur 的批边界(没有则返回 undefined) */
export function nextStopAfter(stops: number[], cur: number): number | undefined {
  for (let i = 0; i < stops.length; i++) if (stops[i] > cur) return stops[i];
  return undefined;
}
