<script setup lang="ts">
/**
 * 对话位置指示器(消息区右侧的刻度条)。
 *
 * 为什么放在这里而不是输入区:对话导航是「我现在在对话的哪个位置」的元信息,
 * 属于消息区的一部分;放在输入区工具条上离正文太远,且挤占了输入区的操作空间。
 * 形态就是一条时间轴刻度:每条消息一个刻度(数量太多时按间距抽样),已读刻度变实、
 * 当前阅读位置的刻度加长加亮,点任一刻度跳到该条消息。
 * 顶部一个导航按钮,点开右侧的对话记录抽屉(见 ChatNavDrawer.vue)。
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

/* 刻度条高度:用 ResizeObserver 实测(窗口缩放/输入区高度变化都要重新算抽样步长) */
const ticksRef = ref<HTMLDivElement | null>(null);
const railH = ref(0);
let ro: ResizeObserver | null = null;
onMounted(() => {
  ro = new ResizeObserver(() => (railH.value = ticksRef.value?.clientHeight ?? 0));
  if (ticksRef.value) ro.observe(ticksRef.value);
  railH.value = ticksRef.value?.clientHeight ?? 0;
});
onBeforeUnmount(() => {
  ro?.disconnect();
  ro = null;
});

/** 刻度最小间距(px):高度不够就按步长抽样,保证刻度之间不糊成一片 */
const TICK_GAP = 7;

const step = computed(() => {
  const n = props.messages.length;
  if (n <= 1) return 1;
  const cap = Math.max(1, Math.floor((railH.value || 260) / TICK_GAP));
  return Math.max(1, Math.ceil(n / cap));
});

interface Tick {
  i: number;
  pct: number;
}

const ticks = computed<Tick[]>(() => {
  const n = props.messages.length;
  if (!n) return [];
  const idx = new Set<number>();
  for (let i = 0; i < n; i += step.value) idx.add(i);
  idx.add(n - 1);
  // 当前阅读位置一定画出来(它可能被抽样跳过了)
  if (props.activeIndex >= 0 && props.activeIndex < n) idx.add(props.activeIndex);
  return [...idx]
    .sort((a, b) => a - b)
    .map((i) => ({ i, pct: n === 1 ? 0 : (i / (n - 1)) * 100 }));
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
  <div class="relative flex-none w-5 pr-1 flex flex-col items-center pt-2 pb-1.5 select-none" aria-label="对话位置">
    <button
      class="nav-rail-btn"
      title="对话导航"
      aria-label="对话导航"
      @click="onOpenDrawer"
    >
      <ListIcon />
    </button>
    <div ref="ticksRef" class="nav-rail-ticks relative flex-1 w-full my-1.5">
      <button
        v-for="t in ticks"
        :key="t.i"
        class="nav-tick"
        :class="{
          'is-passed': t.i <= activeIndex,
          'is-active': t.i === activeIndex,
          'is-user': messages[t.i]?.role === 'user',
          'is-last': isLast(t.i),
        }"
        :style="{ top: `${t.pct}%` }"
        :title="tickTitle(t.i)"
        :aria-label="tickTitle(t.i)"
        @click="onJump(messages[t.i].id)"
      />
    </div>
  </div>
</template>
