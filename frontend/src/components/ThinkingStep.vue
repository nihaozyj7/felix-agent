<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue';
import { ThinkIcon } from './icons';
import StepCard from './StepCard.vue';

const props = defineProps<{
  text: string;
  streaming: boolean;
  /** 完成后 meta 显示的分段信息(如「第 1/3 段」;空则显示「已输出」) */
  roundInfo?: string;
  /** 紧凑时间线行(执行过程折叠块内) */
  compact?: boolean;
  /** 是否随流式自动展开(默认 true);false = 展开状态由 startOpen 决定且不随流式变化 */
  autoExpand?: boolean;
  /** autoExpand=false 时的初始展开状态(气泡内思考块默认展开,让思考正文直接可见) */
  startOpen?: boolean;
}>();

/** 单行截断(步骤卡片头部摘要) */
function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

/** 字数(完成态 meta 展示,长文本折成 1.2k 字) */
const charText = computed(() => {
  const n = props.text.length;
  return n >= 1000 ? `${(n / 1000).toFixed(1)}k 字` : `${n} 字`;
});

/** 完成态 meta:思考段分段信息(如「第 2/3 段」)+ 字数 */
const doneMeta = computed(() => {
  const parts: string[] = [];
  if (props.roundInfo) parts.push(props.roundInfo);
  if (props.text) parts.push(charText.value);
  return parts.length ? parts.join(' · ') : '已思考';
});

/* 流式中展开,播完(streaming=false)自动折叠;用户可手动点击头部切换。
 * autoExpand=false 时不随流式变化,展开状态固定为 startOpen
 * (气泡内思考块:+ 展开,思考正文直接可见;弹层紧凑模式:- 收起)。 */
const open = ref(props.autoExpand === false ? !!props.startOpen : props.streaming);
watch(
  () => props.streaming,
  (s) => {
    if (props.autoExpand === false) return;
    open.value = s;
  }
);

const bodyRef = ref<HTMLDivElement | null>(null);

/* 流式中内容区自动滚动到底部:按帧合并(每个 delta 都同步设置 scrollTop 会多出一次布局) */
let scrollRaf = 0;
watch(
  [() => props.text, () => props.streaming],
  () => {
    if (!props.streaming || scrollRaf) return;
    scrollRaf = requestAnimationFrame(() => {
      scrollRaf = 0;
      const el = bodyRef.value;
      if (el && props.streaming) el.scrollTop = el.scrollHeight;
    });
  },
  { flush: 'post' }
);
onBeforeUnmount(() => {
  if (scrollRaf) cancelAnimationFrame(scrollRaf);
});
</script>

<template>
  <StepCard class-name="thought" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ThinkIcon /></template>
    <template #label>思考过程</template>
    <template v-if="text" #preview>{{ truncate(text, 30) }}</template>
    <template #meta>
      <span class="dot" :class="streaming ? 'running' : 'done'" />
      {{ streaming ? '思考中…' : doneMeta }}
    </template>
    <!-- 思考正文:整段单文本节点渲染(流式时每帧只更新一个文本节点,不再逐行建 span) -->
    <div class="thought-text" :class="{ 'thought-full': !streaming }" ref="bodyRef">{{ text }}<span v-if="streaming" class="stream-cursor" /></div>
  </StepCard>
</template>
