/**
 * 平滑滚动探针的挂载入口(临时,配合 frontend/scrollprobe.html;
 * 只被 scripts/e2e-smooth-scroll.mjs 使用,不是应用入口)。
 *
 * 为什么需要它:「点滚动到底部要有动画」这件事只能逐帧看 —— 瞬移与动画的差别
 * 只体现在动画期间那几十帧的 scrollTop 上(值不是一步到位的)。这里把真实
 * MessageList 挂起来(12 条 > 虚拟滚动阈值 8,连同高度模型与补测一起走),
 * 由脚本触发跳转并逐帧采样 scrollTop。
 */
import { createApp, h, reactive, ref } from 'vue';
import './styles/tailwind.css';
import './styles/theme.css';
import MessageList from './components/MessageList.vue';
import type { ChatMessage } from './types';

const noop = () => {};

/** 12 条(> 虚拟滚动阈值 8):滚动到底与跳转到中间都走真实的虚拟滚动路径。
 *  可用 ?n=60 放大成「长对话」(跳转要跨很久的虚拟窗口平移) */
const query = new URLSearchParams(location.search);
const BASE = Number(query.get('n') || '12');
const messages = reactive<ChatMessage[]>([]);

function pushMsg(i: number) {
  /* 长短交错:估算高度与实测高度天然有偏差,平滑跳转要能在途中自我纠正 */
  const lines = 1 + ((i * 3) % 7) * 2;
  const body = Array.from(
    { length: lines },
    (_, k) => `第 ${i} 条消息的第 ${k + 1} 行正文,用来撑出真实高度与滚动量。`,
  ).join('\n');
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
for (let i = 0; i < BASE; i++) pushMsg(i);

const listRef = ref<{ scrollToMessage?: (id: string) => void } | null>(null);
const progress = ref(0);

const app = createApp({
  render: () =>
    h('div', { class: 'flex h-full min-h-0' }, [
      h(MessageList, {
        ref: listRef,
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
    ]),
});
app.mount('#app');

/** 消息区滚动容器 */
function findScroller(): HTMLElement | null {
  return document.querySelector<HTMLElement>('#app .overflow-y-auto');
}

interface Frame {
  t: number;
  top: number;
  /** 那一刻「滚动到底部」悬浮按钮是否还在 */
  btn: boolean;
}

/** 逐帧采样 scrollTop(act 在开始采样时同步执行,好把触发动作与动画包在同一段采样里) */
function sample(ms: number, act?: () => void): Promise<Frame[]> {
  return new Promise((resolve) => {
    const out: Frame[] = [];
    const t0 = performance.now();
    act?.();
    const tick = (now: number) => {
      const sc = findScroller();
      out.push({
        t: Math.round(now - t0),
        top: Math.round(sc?.scrollTop ?? -1),
        btn: !!document.querySelector('[title="滚动到底部"]'),
      });
      if (now - t0 < ms) requestAnimationFrame(tick);
      else resolve(out);
    };
    requestAnimationFrame(tick);
  });
}

interface Probe {
  snapshot(): { top: number; height: number; client: number; btn: boolean };
  /** 直接设到「全高的 ratio」处(用户手动滚上去,会取消跟随) */
  scrollToRatio(ratio: number): Promise<void>;
  /** 点「滚动到底部」并采样 */
  clickBottom(ms: number): Promise<Frame[]>;
  /** 跳到某条消息并采样 */
  jump(id: string, ms: number): Promise<Frame[]>;
  /** 追加一条消息(自动到底该是瞬时的)并采样 */
  append(ms: number): Promise<Frame[]>;
  /** 消息 id 的节点当前在视口里的位置(未挂载 = null) */
  msgRect(id: string): { top: number; scrollerTop: number } | null;
  progress(): number;
}

(window as unknown as { __probe: Probe }).__probe = {
  snapshot() {
    const sc = findScroller();
    return {
      top: Math.round(sc?.scrollTop ?? -1),
      height: sc?.scrollHeight ?? -1,
      client: sc?.clientHeight ?? -1,
      btn: !!document.querySelector('[title="滚动到底部"]'),
    };
  },
  scrollToRatio(ratio: number) {
    const sc = findScroller();
    if (!sc) return Promise.resolve();
    sc.scrollTop = (sc.scrollHeight - sc.clientHeight) * ratio;
    return new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r())));
  },
  clickBottom(ms: number) {
    return sample(ms, () => {
      const btn = document.querySelector<HTMLButtonElement>('[title="滚动到底部"]');
      if (!btn) throw new Error('「滚动到底部」按钮不存在(上滑之后它应出现)');
      btn.click();
    });
  },
  jump(id: string, ms: number) {
    return sample(ms, () => {
      void listRef.value?.scrollToMessage?.(id);
    });
  },
  append(ms: number) {
    return sample(ms, () => pushMsg(messages.length));
  },
  msgRect(id: string) {
    const sc = findScroller();
    const el = document.getElementById(`msg-${id}`);
    if (!sc || !el) return null;
    return {
      top: Math.round(el.getBoundingClientRect().top - sc.getBoundingClientRect().top + sc.scrollTop),
      scrollerTop: Math.round(sc.scrollTop),
    };
  },
  progress() {
    return progress.value;
  },
};
