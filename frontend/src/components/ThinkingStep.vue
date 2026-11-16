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
}>();

/** 单行截断(步骤卡片头部摘要) */
function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

/**
 * 折叠态摘要:截取思考正文的「最后一段话」作为思考过程的显示。
 * 开头往往是铺垫,收尾才是结论——看最后一段就能知道这段思考在干什么;
 * 完整正文点开展开再看。
 */
function lastPara(s: string): string {
  const parts = s
    .split(/\n+/)
    .map((p) => p.trim())
    .filter(Boolean);
  const last = parts.length > 0 ? parts[parts.length - 1] : s.trim();
  return truncate(last, 60);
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

/* 流式中展开(灰色正文实时可见),播完(streaming=false)自动收成一行摘要——
 * 头部保留「思考过程 · 最后一段话摘要 · 第 X/N 段 · 字数」,点击可重新展开回看全文。 */
const open = ref(props.streaming);
watch(
  () => props.streaming,
  (s) => {
    open.value = s;
  }
);

const bodyRef = ref<HTMLDivElement | null>(null);

/* 正文懒挂载:折叠态不把整段思考文本留在 DOM 里(历史气泡的思考动辄几万字,
 * 长对话每个气泡都挂一份会明显抬高内存与首帧渲染成本);
 * 收起时等折叠过渡(240ms)走完再移除,否则高度会瞬间归零、看着像闪了一下。 */
const showBody = ref(open.value);
let bodyTimer: number | undefined;
watch(open, (o) => {
  if (bodyTimer !== undefined) {
    window.clearTimeout(bodyTimer);
    bodyTimer = undefined;
  }
  if (o) {
    showBody.value = true;
    return;
  }
  bodyTimer = window.setTimeout(() => {
    showBody.value = false;
    bodyTimer = undefined;
  }, 320);
});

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
  if (bodyTimer !== undefined) window.clearTimeout(bodyTimer);
});
</script>

<template>
  <StepCard class-name="thought" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ThinkIcon /></template>
    <template #label>思考过程</template>
    <!-- 折叠态摘要:显示思考正文的最后一段话(而不是开头一截) -->
    <template v-if="text" #preview>{{ lastPara(text) }}</template>
    <template #meta>
      <span class="dot" :class="streaming ? 'running' : 'done'" />
      {{ streaming ? '思考中…' : doneMeta }}
    </template>
    <!-- 思考正文:整段单文本节点渲染(流式时每帧只更新一个文本节点,不再逐行建 span) -->
    <div v-if="showBody" class="thought-text" :class="{ 'thought-full': !streaming }" ref="bodyRef">{{ text }}<span v-if="streaming" class="stream-cursor" /></div>
  </StepCard>
</template>
