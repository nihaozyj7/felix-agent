/**
 * 展开 / 收起时的尺寸过渡工具。
 *
 * 三处折叠(整条回复的过程折叠、块内工具调用详情、思考过程的灯泡↔卡片)都是靠「挂载或移除 DOM」
 * 切换内容,而 CSS 无法从 auto 过渡到一个具体长度,所以尺寸变化只能由脚本量出来再过渡:
 *
 *  - 高度:直接过渡**发生变化的那个区域**本身(0 ↔ 自然高度)。下方内容因此是被平滑「推着走」,
 *    而不是瞬间跳位;结束时把内联样式交还给布局(回到 auto)。
 *  - 宽度:气泡列是 fit-content 撑开的,内容一变宽就立刻变宽,单靠局部元素补不回来。
 *    所以整列按量到的像素过渡,序列结束后同样交还 fit-content。
 *
 * 两侧都遵循 prefers-reduced-motion:减少动效时直接切换(调用方的 DOM 变更照常发生)。
 */

/** 过渡时长与曲线(与 tailwind.css 里折叠区的 220~240ms 同一档) */
const SIZE_MS = 240;
const SIZE_EASE = 'var(--ease-out-soft)';

/** 用户偏好减少动效 */
export function reduceMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

/** 气泡列:决定气泡宽度的那个 fit-content 容器(由 MessageItem 打上 .layout-morph 标记)。
 *  宽度只能在这一层过渡——它下面任何一层都不是宽度的决定者。 */
export function bubbleBox(from: Element | null | undefined): HTMLElement | null {
  const el = from?.closest?.('.layout-morph');
  return el instanceof HTMLElement ? el : null;
}

/* ---------- 气泡列宽高 ---------- */

/** 展开/收起前后的尺寸(改动 DOM 之前量一次,DOM 更新后再量一次) */
export interface BoxSize {
  w: number;
  h: number;
}

/** 已过渡过的列 → 原始内联宽高(收尾时还原) */
const boxSaved = new WeakMap<HTMLElement, { w: string; h: string }>();
const boxTimers = new WeakMap<HTMLElement, number>();

/** 改动 DOM 之前记下气泡列尺寸(拿不到就是 0,调用方随后什么都不做) */
export function captureSize(box: HTMLElement | null): BoxSize {
  if (!box) return { w: 0, h: 0 };
  const r = box.getBoundingClientRect();
  return { w: r.width, h: r.height };
}

function finishBox(box: HTMLElement): void {
  const t = boxTimers.get(box);
  if (t !== undefined) {
    window.clearTimeout(t);
    boxTimers.delete(box);
  }
  const prev = boxSaved.get(box);
  if (!prev) return;
  boxSaved.delete(box);
  box.style.transition = '';
  box.style.width = prev.w;
  box.style.height = prev.h;
}

/** DOM 更新后:把气泡列从旧尺寸过渡到当前自然尺寸,结束后交还 fit-content / auto。
 *  必须在下一帧绘制之前调用(即 nextTick 之后立刻同步调用),否则会先闪一帧新尺寸。
 *
 *  宽度是主用途(fit-content 撑开的列,内容一变宽就立刻变宽)。
 *  高度默认不动:变化区域自己已经在做高度过渡,列高度跟着它走就是连续的;此时再在列上
 *  钉一次高度反而会量到「区域内过渡刚起步」的值,动画被压成别的长度。
 *  只有「移除的内容里还夹着不在过渡容器内的兄弟元素」(如折叠区与末组之间那条分隔线)
 *  这种没有区域可承担的位移,才用 height: true 让列自己吸收。 */
export function animateSizeFrom(
  box: HTMLElement | null,
  from: BoxSize,
  opts?: { height?: boolean }
): void {
  if (!box || !from.w || reduceMotion()) return;
  const r = box.getBoundingClientRect();
  const w1 = r.width;
  const h1 = r.height;
  if (!w1) return;
  const wChanged = Math.abs(w1 - from.w) >= 0.5;
  const hChanged = !!opts?.height && !!from.h && Math.abs(h1 - from.h) >= 0.5;
  if (!wChanged && !hChanged) return;
  finishBox(box);
  boxSaved.set(box, { w: box.style.width, h: box.style.height });
  box.style.transition = 'none';
  if (wChanged) box.style.width = `${from.w}px`;
  if (hChanged) box.style.height = `${from.h}px`;
  void box.offsetWidth; // 强制 reflow:否则起始值与目标值落在同一帧,过渡不会触发
  const parts: string[] = [];
  if (wChanged) parts.push(`width ${SIZE_MS}ms ${SIZE_EASE}`);
  if (hChanged) parts.push(`height ${SIZE_MS}ms ${SIZE_EASE}`);
  box.style.transition = parts.join(', ');
  if (wChanged) box.style.width = `${w1}px`;
  if (hChanged) box.style.height = `${h1}px`;
  boxTimers.set(
    box,
    window.setTimeout(() => finishBox(box), SIZE_MS + 60)
  );
}

/* ---------- 高度:发生变化的区域 ---------- */

/** 过渡中的元素 → 原始内联样式(收尾时整份还原) */
const heightSaved = new WeakMap<
  HTMLElement,
  {
    height: string;
    overflow: string;
    transition: string;
    pt: string;
    pb: string;
    mt: string;
    mb: string;
  }
>();

/** 父级 flex 的竖向 gap(px)。折叠区前后各有一条 gap,而收起态(折叠区不在)只有一条:
 *  区域收成 0 高后若不处理,结构上多出来的那条 gap 会让下方内容多占 6px,
 *  移除 DOM 的那一帧刚好少掉这 6px —— 卡片高度跟着跳一下,看上去就是「抖一下」。
 *  absorbGap 打开时,这段差额由 margin-top 承担并同步过渡(起点 -gap、终点 0)。
 *  只吃一侧:多出来的是一条 gap,两侧都吃会多减 6px,反而反向弹一次。 */
function parentRowGap(el: HTMLElement): number {
  const p = el.parentElement;
  if (!p) return 0;
  return parseFloat(getComputedStyle(p).rowGap || '0') || 0;
}
const heightTimers = new WeakMap<HTMLElement, number>();

function saveHeight(el: HTMLElement): void {
  if (heightSaved.has(el)) return;
  heightSaved.set(el, {
    height: el.style.height,
    overflow: el.style.overflow,
    transition: el.style.transition,
    pt: el.style.paddingTop,
    pb: el.style.paddingBottom,
    mt: el.style.marginTop,
    mb: el.style.marginBottom,
  });
}

function restoreHeight(el: HTMLElement): void {
  const t = heightTimers.get(el);
  if (t !== undefined) {
    window.clearTimeout(t);
    heightTimers.delete(el);
  }
  const s = heightSaved.get(el);
  heightSaved.delete(el);
  if (!s) return;
  el.style.transition = s.transition;
  el.style.height = s.height;
  el.style.overflow = s.overflow;
  el.style.paddingTop = s.pt;
  el.style.paddingBottom = s.pb;
  el.style.marginTop = s.mt;
  el.style.marginBottom = s.mb;
}

/** 取消进行中的高度过渡并立刻还原内联样式(过渡期间状态又变回去时用):
 *  定时器与内联的 height/overflow/transition 一并清掉,元素回到自然尺寸。 */
export function cancelHeight(el: HTMLElement | null): void {
  if (el) restoreHeight(el);
}

/** 区域从 0 长到自然高度(展开):下方内容被平滑推下去。调用时元素必须已挂载且尚未绘制。
 *  absorbGap=true 时把前后两条父级 flex gap 一起过渡(起点 -gap、终点 0),
 *  展开开始时下方内容不会被这两条 gap 先顶一下。 */
export function growHeight(el: HTMLElement | null, ms = SIZE_MS, absorbGap = false): void {
  if (!el) return;
  restoreHeight(el);
  if (reduceMotion()) return;
  const cs = getComputedStyle(el);
  const padTop = cs.paddingTop;
  const padBottom = cs.paddingBottom;
  const gap = absorbGap ? parentRowGap(el) : 0;
  saveHeight(el);
  el.style.overflow = 'hidden';
  el.style.transition = 'none';
  el.style.height = '0px';
  el.style.paddingTop = '0px';
  el.style.paddingBottom = '0px';
  if (gap) el.style.marginTop = `-${gap}px`;
  /* 目标高度连同 padding 一起量:先把内边距与 height:auto 还原成目标形态量一次亚像素高度,
   * 量完立刻压回 0 —— 全在同一帧内完成,不会绘制出中间态。
   * 不用 scrollHeight:它把结果圆整成整数,与自然高度差一两像素时,过渡结束交还 auto
   * 的那一帧下方内容会轻微跳一下(折叠区越靠上越明显)。 */
  el.style.paddingTop = padTop;
  el.style.paddingBottom = padBottom;
  el.style.height = 'auto';
  const target = el.getBoundingClientRect().height;
  el.style.height = '0px';
  el.style.paddingTop = '0px';
  el.style.paddingBottom = '0px';
  if (!target) {
    restoreHeight(el);
    return;
  }
  void el.offsetHeight; // 强制 reflow:让 0 成为过渡的起点
  el.style.transition =
    `height ${ms}ms ${SIZE_EASE}, padding-top ${ms}ms ${SIZE_EASE}, padding-bottom ${ms}ms ${SIZE_EASE}` +
    (gap ? `, margin-top ${ms}ms ${SIZE_EASE}` : '');
  el.style.height = `${target}px`;
  el.style.paddingTop = padTop;
  el.style.paddingBottom = padBottom;
  if (gap) el.style.marginTop = '0px';
  heightTimers.set(
    el,
    window.setTimeout(() => restoreHeight(el), ms + 40)
  );
}

/** 区域从当前高度收到 0(收起)。then 在收拢播完后调用,调用方在那里移除 DOM。
 *  收拢期间 el 自己有 overflow:hidden,内容随高度一起被裁掉,不会溢出到下方。
 *  absorbGap=true 时同时把前后两条父级 flex gap 用负 margin 吃掉:区域收成 0 后
 *  两条 gap 若还留着,移除 DOM 的那一帧下方内容会突然上跳 2×gap。 */
export function shrinkHeight(
  el: HTMLElement | null,
  then?: () => void,
  ms = SIZE_MS,
  absorbGap = false
): void {
  if (!el) {
    then?.();
    return;
  }
  restoreHeight(el);
  if (reduceMotion()) {
    then?.();
    return;
  }
  const gap = absorbGap ? parentRowGap(el) : 0;
  saveHeight(el);
  /* 起点用亚像素高度(不用 scrollHeight 的整数近似):差一两像素时,点开的那一帧会先跳一下 */
  const target = el.getBoundingClientRect().height;
  el.style.overflow = 'hidden';
  el.style.transition = 'none';
  el.style.height = `${target}px`;
  void el.offsetHeight; // 强制 reflow:让当前高度成为过渡的起点
  el.style.transition =
    `height ${ms}ms ${SIZE_EASE}, padding-top ${ms}ms ${SIZE_EASE}, padding-bottom ${ms}ms ${SIZE_EASE}` +
    (gap ? `, margin-top ${ms}ms ${SIZE_EASE}` : '');
  el.style.height = '0px';
  el.style.paddingTop = '0px';
  el.style.paddingBottom = '0px';
  if (gap) el.style.marginTop = `-${gap}px`;
  heightTimers.set(
    el,
    window.setTimeout(() => {
      /* 先回调再还原内联样式:收拢到 0 的元素一旦还原高度就立刻弹回原尺寸,
       * 而调用方通常正是在 then 里移除 DOM,顺序反了这一帧会量到弹回后的高度 */
      then?.();
      restoreHeight(el);
    }, ms + 20)
  );
}
