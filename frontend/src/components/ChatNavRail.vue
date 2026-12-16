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
}

const ticks = computed<Tick[]>(() => {
  const n = props.messages.length;
  if (!n) return [];
  const idx = new Set<number>();
  for (let i = 0; i < n; i += step.value) idx.add(i);
  idx.add(n - 1);
  // 当前阅读位置一定画出来(它可能被抽样跳过了)
  if (props.activeIndex >= 0 && props.activeIndex < n) idx.add(props.activeIndex);
  return [...idx].sort((a, b) => a - b).map((i) => ({ i }));
});

/** 刻度悬浮说明:谁的、大致内容 */
const tickTitle = (i: number): string => {
  const m = props.messages[i];
  if (!m) return '';
  const head = m.role === 'user' ? '我' : 'AI';
  const raw = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
  const body = raw.replace(/\s+/g, ' ').trim();
  return `${head} · 第 ${i + 1}/${props.messages.length} 条${body ? `:${body.slice(0, 60)}` : ''}`;
};

/** 最后一条(最新)的刻度:用户往往想一键到底 */
const isLast = (i: number): boolean => i === props.messages.length - 1;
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
            'is-user': messages[t.i]?.role === 'user',
            'is-last': isLast(t.i),
          }"
          :title="tickTitle(t.i)"
          :aria-label="tickTitle(t.i)"
          @click="onJump(messages[t.i].id)"
        />
      </div>
    </div>
  </div>
</template>
