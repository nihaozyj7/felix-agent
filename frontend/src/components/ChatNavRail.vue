<script setup lang="ts">
/**
 * 对话位置指示器(消息区右侧的刻度条)。
 *
 * 为什么放在这里而不是输入区:对话导航是「我现在在对话的哪个位置」的元信息,
 * 属于消息区的一部分;放在输入区工具条上离正文太远,且挤占了输入区的操作空间。
 *
 * 形态就是一条时间轴刻度:每条消息一个刻度,**按固定间距排成一串并垂直居中**,
 * 不再把整列高度等距撑满——撑满时消息一少刻度就被拉得很散,读不出「一串刻度」的语义。
 * 总量超出可用高度时才按步长抽样。已读刻度变实、当前阅读位置的刻度加长加亮,点任一刻度跳到该条消息。
 * 整列平时隐身(安静的元信息),**鼠标靠近这一列或消息区正在滚动时**才淡入。
 * 刻度上方一个导航按钮,点开右侧的对话记录抽屉(见 ChatNavDrawer.vue)。
 *
 * 布局上它是**绝对定位浮层**(见 tailwind.css 的 .nav-rail):不占消息区的宽度,
 * 否则消息区的滚动条会被挤到列表内缘;正文右侧的让位由 MessageList 滚动容器的 pr 补。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { ChatMessage } from '../types';
import { segmentsToText } from '../streamModel';
import { ListIcon } from './icons';

const props = defineProps<{
  messages: ChatMessage[];
  /** 当前阅读位置的消息下标(由消息列表按视口位置算出) */
  activeIndex: number;
  onJump: (msgId: string) => void;
  onOpenDrawer: () => void;
}>();

/* 列高实测:窗口缩放、输入区高度变化都要重算抽样步长 */
const rootRef = ref<HTMLDivElement | null>(null);
const railH = ref(0);
let ro: ResizeObserver | null = null;

/* 可见性:平时隐身,鼠标靠近这一列 或 消息区正在滚动时淡入。
 * 滚动用 document 上的捕获监听(scroll 不冒泡),停手约 0.9s 后重新隐身。 */
const hovered = ref(false);
const scrolling = ref(false);
let scrollTimer: number | undefined;
const visible = computed(() => hovered.value || scrolling.value);

function onAnyScroll() {
  scrolling.value = true;
  if (scrollTimer) window.clearTimeout(scrollTimer);
  scrollTimer = window.setTimeout(() => {
    scrolling.value = false;
    scrollTimer = undefined;
  }, 900);
}

onMounted(() => {
  ro = new ResizeObserver(() => (railH.value = rootRef.value?.clientHeight ?? 0));
  if (rootRef.value) ro.observe(rootRef.value);
  railH.value = rootRef.value?.clientHeight ?? 0;
  document.addEventListener('scroll', onAnyScroll, true);
});
onBeforeUnmount(() => {
  ro?.disconnect();
  ro = null;
  document.removeEventListener('scroll', onAnyScroll, true);
  if (scrollTimer) window.clearTimeout(scrollTimer);
});

/** 刻度间距固定:相邻刻度之间 12px,加上刻度自身高度 4px = 16px 一条
 *  (与 tailwind.css 的 .nav-rail-ticks gap 同步;.nav-tick::after 的热区高度也必须等于它) */
const TICK_PITCH = 16;
/** 按钮 + 上下留白占掉的高度(按钮 24px + 上间距 8px + 刻度串上下 margin 6px),剩下的才给刻度串 */
const HEAD_ROOM = 46;

const maxTicks = computed(() => Math.max(1, Math.floor(((railH.value || 400) - HEAD_ROOM) / TICK_PITCH)));

const step = computed(() => {
  const n = props.messages.length;
  if (n <= 1) return 1;
  return Math.max(1, Math.ceil(n / maxTicks.value));
});

interface Tick {
  i: number;
  /** 该条消息的 id(点击跳转用,模板不必再回查 messages) */
  id: string;
  /** 悬浮说明与无障碍标签**共用这一份** */
  title: string;
  isUser: boolean;
  isLast: boolean;
}

/** 每条消息的「正文摘要」缓存(最多 60 字)。
 *
 * 为什么要缓存:摘要要拼整条正文 + 全文正则折叠空白,而流式每帧 messages 都是**新数组**
 * (见 useConversations 的 patchMsg:数组、对话对象都是新的,但**只有被 patch 的那条
 * 消息对象是新的**,其余消息对象保持同一引用),于是 ticks 每帧重算、摘要每帧重算一遍。
 * 按**消息对象**做键就只剩正在流式的那一条命中不了,每帧成本从「所有刻度 × 整条正文」
 * 降到「1 条正文 + N 次 WeakMap 查表」。
 *
 * 前提:消息对象一旦创建就不再被原地修改(所有改动都走 patchMsg 新建对象),所以
 * 同一个对象对应的正文永远不变;若哪天出现原地改 m.text 的写法,这里的缓存会返回旧摘要。 */
const summaryCache = new WeakMap<ChatMessage, string>();

/** 消息正文压成一行(折叠空白 + 截断 60 字) */
const msgSummary = (m: ChatMessage): string => {
  const hit = summaryCache.get(m);
  if (hit !== undefined) return hit;
  const raw = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
  const body = raw.replace(/\s+/g, ' ').trim().slice(0, 60);
  summaryCache.set(m, body);
  return body;
};

const ticks = computed<Tick[]>(() => {
  const n = props.messages.length;
  if (!n) return [];
  const idx = new Set<number>();
  for (let i = 0; i < n; i += step.value) idx.add(i);
  idx.add(n - 1);
  // 当前阅读位置一定画出来(它可能被抽样跳过了)
  if (props.activeIndex >= 0 && props.activeIndex < n) idx.add(props.activeIndex);
  return [...idx].sort((a, b) => a - b).map((i) => {
    const m = props.messages[i];
    const head = m.role === 'user' ? '我' : 'AI';
    const body = msgSummary(m);
    return {
      i,
      id: m.id,
      /* 「第 i+1/n 条」里含总数,所以标题不能在摘要缓存里算死:前缀每次现拼(纯字符串拼接) */
      title: `${head} · 第 ${i + 1}/${n} 条${body ? `:${body}` : ''}`,
      isUser: m.role === 'user',
      /* 最后一条(最新)的刻度:用户往往想一键到底 */
      isLast: i === n - 1,
    };
  });
});
</script>

<template>
  <div
    ref="rootRef"
    class="nav-rail"
    :class="{ 'is-visible': visible }"
    @mouseenter="hovered = true"
    @mouseleave="hovered = false"
  >
    <div class="nav-rail-inner">
      <button class="nav-rail-btn" title="对话导航" aria-label="对话导航" @click="onOpenDrawer">
        <ListIcon />
      </button>
      <div class="nav-rail-ticks">
        <button
          v-for="t in ticks"
          :key="t.i"
          class="nav-tick"
          :data-i="t.i"
          :class="{
            'is-passed': t.i <= activeIndex,
            'is-active': t.i === activeIndex,
            'is-user': t.isUser,
            'is-last': t.isLast,
          }"
          :title="t.title"
          :aria-label="t.title"
          @click="onJump(t.id)"
        />
      </div>
    </div>
  </div>
</template>
