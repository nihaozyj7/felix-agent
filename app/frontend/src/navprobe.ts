/**
 * 对话位置指示器探针的挂载入口(临时,配合 frontend/navprobe.html;
 * 只被 scripts/e2e-nav-rail.mjs 使用,不是应用入口)。
 *
 * 为什么需要它:指示器「滚到底了还停在第 2 根刻度」这种 bug 靠读代码猜不准
 * (虚拟滚动的偏移量、实测高度、scrollTop 三者谁错了都表现成同一个症状),
 * 必须真的滚一次、把「阅读位置下标 / 每根刻度的状态 / 内容高度」一起打印出来。
 */
import { createApp, h, ref } from 'vue';
import './styles/tailwind.css';
import './styles/theme.css';
import MessageList from './components/MessageList.vue';
import ChatNavRail from './components/ChatNavRail.vue';
import type { ChatMessage } from './types';

/** 消息条数(可用 ?n=20 放大) */
const query = new URLSearchParams(location.search);
const n = Number(query.get('n') || '10');
/** ?fit=1:每条只有一行(整段对话不足一屏)——复现「滚不动、指示器却停在第二条」那个场景 */
const fit = query.get('fit') === '1';
/** ?tall=1:每 5 条插一条 60 行的长消息(远高于 OVERSCAN)——
 *  验证虚拟渲染窗口始终盖住视口(跨过下边界的长消息被漏掉时视口里会出现整段空白) */
const tall = query.get('tall') === '1';

/** 造 n 条长度不等的消息:长短交错,才能看出「估算高度 vs 实测高度」的偏差 */
const messages: ChatMessage[] = [];
for (let i = 0; i < n; i++) {
  let lines = fit ? 1 : 1 + (i % 4) * 3;
  if (tall && i % 5 === 4) lines = 60;
  const body = Array.from({ length: lines }, (_, k) => `第 ${i} 条消息的第 ${k + 1} 行正文,用来撑出真实高度。`).join('\n');
  if (i % 2 === 0) {
    messages.push({ id: `m${i}`, role: 'user', time: '12:00', text: body });
  } else {
    messages.push({
      id: `m${i}`,
      role: 'ai',
      time: '12:00',
      segments: [{ type: 'text', id: `t${i}`, text: body, open: false }],
      text: body,
    });
  }
}

const progress = ref(0);
const drawer = ref(false);

const noop = () => {};
const app = createApp({
  render: () =>
    h('div', { class: 'flex h-full min-h-0' }, [
      h(MessageList, {
        convId: 'probe',
        messages,
        streaming: false,
        streamRate: 0,
        tokRate: 0,
        liveTokRate: 0,
        alignTarget: null,
        onSaveAttachment: noop,
        onRevealAttachment: noop,
        onReadAttachment: async () => null,
        onReadInlineHtml: async () => null,
        onSaveFolder: noop,
        onRegenerate: noop,
        onRevertHere: noop,
        onFork: noop,
        onStartEdit: noop,
        onDeleteMsg: noop,
        onReanswer: noop,
        onContinue: noop,
        onOpenPath: noop,
        onProgress: (i: number) => (progress.value = i),
      }),
      h(ChatNavRail, {
        messages,
        activeIndex: progress.value,
        onJump: noop,
        onOpenDrawer: () => (drawer.value = true),
      }),
    ]),
});
app.mount('#app');

/** 消息区滚动容器(带 overflow-y-auto 且含消息气泡的那一个) */
function findScroller(): HTMLElement | null {
  const els = [...document.querySelectorAll<HTMLElement>('#app .overflow-y-auto')];
  return els.find((el) => el.querySelector('[id^="msg-"]') || el === els[0]) ?? null;
}

/** 脚本读取的快照:视口位置 + 每根刻度(归属的消息下标/是否当前/像素位置) */
interface Snapshot {
  progress: number;
  scrollTop: number;
  scrollHeight: number;
  clientHeight: number;
  ticks: { i: number; active: boolean; passed: boolean; top: number; height: number }[];
  msgs: { id: string; top: number; height: number }[];
}

(window as unknown as { __probe: unknown }).__probe = {
  snapshot(): Snapshot {
    const scroller = findScroller();
    const tickEls = [...document.querySelectorAll<HTMLElement>('.nav-tick')];
    const tickTops = tickEls.map((t) => t.getBoundingClientRect().top);
    const msgEls = [...document.querySelectorAll<HTMLElement>('[id^="msg-"]')];
    return {
      progress: progress.value,
      scrollTop: scroller?.scrollTop ?? -1,
      scrollHeight: scroller?.scrollHeight ?? -1,
      clientHeight: scroller?.clientHeight ?? -1,
      ticks: tickEls.map((t, k) => ({
        i: Number(t.dataset.i ?? k),
        active: t.classList.contains('is-active'),
        passed: t.classList.contains('is-passed'),
        top: tickTops[k],
        height: t.getBoundingClientRect().height,
      })),
      msgs: msgEls.map((el) => ({
        id: el.id,
        top: el.getBoundingClientRect().top,
        height: el.getBoundingClientRect().height,
      })),
    };
  },
  /** 滚到「全高的 ratio」位置(0~1),返回 Promise 让脚本等一帧 */
  scrollToRatio(ratio: number): Promise<void> {
    const scroller = findScroller();
    if (!scroller) return Promise.resolve();
    scroller.scrollTop = (scroller.scrollHeight - scroller.clientHeight) * ratio;
    return new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r())));
  },
  /** 滚到指定像素位置,等两帧让渲染窗口按新视口重算完 */
  scrollToPx(px: number): Promise<void> {
    const scroller = findScroller();
    if (!scroller) return Promise.resolve();
    scroller.scrollTop = px;
    return new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r())));
  },
  /** 视口内最长的「没有气泡覆盖」竖直空白带高度(px):
   *  虚拟渲染窗口没盖住视口时,那段空白只有一个占位块,量出来就是几百 px。 */
  maxBlank(): number {
    const scroller = findScroller();
    if (!scroller) return 99999;
    const box = scroller.getBoundingClientRect();
    const segs = [...scroller.querySelectorAll<HTMLElement>('[id^="msg-"]')]
      .map((el) => el.getBoundingClientRect())
      .map((r): [number, number] => [Math.max(box.top, r.top), Math.min(box.bottom, r.bottom)])
      .filter(([a, b]) => b > a)
      .sort((x, y) => x[0] - y[0]);
    let cur = box.top;
    let maxGap = 0;
    for (const [a, b] of segs) {
      if (a > cur) maxGap = Math.max(maxGap, a - cur);
      if (b > cur) cur = b;
    }
    return Math.max(maxGap, box.bottom - cur);
  },
  /** 高亮刻度的「第几根」(-1 = 没有) */
  activeTick(): number {
    return [...document.querySelectorAll<HTMLElement>('.nav-tick')].findIndex((t) => t.classList.contains('is-active'));
  },
  total(): number {
    return messages.length;
  },
};
