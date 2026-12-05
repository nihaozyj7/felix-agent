/**
 * 弹出面板的「视口钳制」定位。
 *
 * 原先状态栏面板写成 `absolute right-0 bottom-full`:absolute 是相对**触发按钮**定位,
 * 而状态栏上的按钮并不在窗口右端(右侧还排着消息数/上下文/token 等项),面板宽度又是固定的。
 * 窗口一窄,面板右边缘跟着按钮停在窗口中部,左边缘就被推到窗口外、整块被裁掉看不见。
 * 这里改成 fixed + 每次按「按钮矩形 + 视口尺寸」重算位置,把面板夹在视口内:
 *   - 横向:默认右边缘对齐按钮(与按钮保持视觉联系),放不下时再整体左移到窗口内;
 *     宽度也随窗口收窄,不会出现「宽度固定 → 必然溢出」。
 *   - 纵向:向上弹时底边贴按钮顶,高度上限取「按钮顶到窗口顶」的剩余空间;
 *     向下弹时对称处理。
 */
import { nextTick, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue';

/** 面板与窗口边缘至少留出的距离 */
const VIEWPORT_PAD = 8;
/** 面板与触发按钮之间的间距 */
const ANCHOR_GAP = 4;
/** 面板最窄宽度:再窄内容就没法读了,宁可让高度方向滚动 */
const MIN_WIDTH = 220;
/** 面板最小高度:窗口极矮时优先保证能滚动看内容 */
const MIN_HEIGHT = 96;

export interface ViewportPanelOptions {
  /** 触发按钮;定位以它的矩形为基准 */
  anchor: Ref<HTMLElement | null | undefined>;
  /** 面板期望宽度(px),窗口放不下时自动收窄 */
  width: number;
  /** 面板期望高度上限(px),还会再受「到窗口顶/底的距离」约束 */
  maxHeight: number;
  /** up = 面板挂在按钮上方(状态栏在窗口底部);down = 挂在按钮下方(顶栏) */
  direction?: 'up' | 'down';
  /**
   * 位置轮询间隔(ms,默认 1000;传 0 关闭)。
   * 按钮的**位置**会因状态栏其它项变宽而移动(token 位数变多、出现「压缩中」标签),
   * 这类变化既不触发 resize 也不改变按钮自身尺寸,ResizeObserver 抓不到;
   * 面板只在打开期间存在,每秒读一次矩形(值没变就不写 style、不触发渲染)足够便宜。
   */
  pollMs?: number;
}

export function useViewportPanel(opts: ViewportPanelOptions) {
  /** 未定位前先隐藏,避免首帧闪到错误位置(onMounted 里同步定位后再显示) */
  const style = ref<Record<string, string>>({ visibility: 'hidden' });

  /** 按当前按钮矩形与视口尺寸重算位置 */
  const place = (): void => {
    const el = opts.anchor.value;
    if (!el || typeof window === 'undefined') return;
    const r = el.getBoundingClientRect();
    // 按钮还没布局(或已随父级销毁):保持隐藏,别按 0 值算出一屏外的坐标
    if (r.width === 0 && r.height === 0) return;

    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const w = Math.max(MIN_WIDTH, Math.min(opts.width, vw - VIEWPORT_PAD * 2));

    // 横向:右边缘对齐按钮,再夹进视口左右边界
    let left = r.right - w;
    left = Math.min(left, vw - VIEWPORT_PAD - w);
    left = Math.max(VIEWPORT_PAD, left);

    // 纵向:向上弹时底边 = 按钮顶 - 间距;可用高度从窗口顶算起
    const up = opts.direction !== 'down';
    const avail = up
      ? r.top - ANCHOR_GAP - VIEWPORT_PAD
      : vh - r.bottom - ANCHOR_GAP - VIEWPORT_PAD;
    const maxHeight = Math.max(MIN_HEIGHT, Math.min(opts.maxHeight, avail));

    const next: Record<string, string> = {
      left: `${Math.round(left)}px`,
      width: `${Math.round(w)}px`,
      maxHeight: `${Math.round(maxHeight)}px`,
      visibility: 'visible',
    };
    if (up) next.bottom = `${Math.round(vh - r.top + ANCHOR_GAP)}px`;
    else next.top = `${Math.round(r.bottom + ANCHOR_GAP)}px`;
    // 值没变就不写 style,轮询到这个分支时不会引起任何渲染
    if (Object.keys(next).some((k) => style.value[k] !== next[k])) style.value = next;
  };

  let pollTimer: number | null = null;
  onMounted(() => {
    place();
    // 窗口尺寸变化会同时移动按钮(状态栏项随之显隐),重新钳制一次即可
    window.addEventListener('resize', place);
    const pollMs = opts.pollMs ?? 1000;
    if (pollMs > 0) pollTimer = window.setInterval(place, pollMs);
  });

  // 锚点晚到(ref 赋值晚于面板挂载)时补一次定位,否则面板会一直是隐藏态
  watch(opts.anchor, () => void nextTick(place), { flush: 'post' });

  onBeforeUnmount(() => {
    window.removeEventListener('resize', place);
    if (pollTimer !== null) window.clearInterval(pollTimer);
  });

  return { style, place };
}
