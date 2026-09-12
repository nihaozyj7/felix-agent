<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import type { Seg } from '../types';
import { markdownToBlocksIncremental, type MarkdownParseCache } from '../utils/markdown';
import { BodyIcon } from './icons';
import StepCard from './StepCard.vue';
import MdBlocks from './MdBlocks.vue';

const props = defineProps<{
  /** 正文段(输出块主体) */
  seg: Extract<Seg, { type: 'text' }>;
  /** 思考段(可选):灰色显示在正文上方 */
  think?: Extract<Seg, { type: 'think' }>;
  pk: string;
  onOpenPath: (path: string) => void;
  /** 紧凑时间线行(执行过程折叠块内) */
  compact?: boolean;
}>();

function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

/* 流式中展开(思考或正文有一个仍在接收),播完折叠;用户可手动点击头部切换 */
const streaming = computed(() => props.seg.open || !!props.think?.open);
const open = ref(streaming.value);
watch(streaming, (s) => {
  open.value = s;
});

/* 增量解析缓存(同 FinalAnswer):复用前面已稳定的块,避免流式期间逐帧全量解析 */
let mdCache: MarkdownParseCache | null = null;
const blocks = computed(() => {
  const res = markdownToBlocksIncremental(props.seg.text, mdCache);
  mdCache = res.cache;
  return res.blocks;
});
const thinkLines = computed(() => (props.think?.text ?? '').split('\n'));
</script>

<template>
  <StepCard class-name="round-output" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><BodyIcon /></template>
    <template #label>输出</template>
    <template v-if="seg.text" #preview>{{ truncate(seg.text, 30) }}</template>
    <template #meta>
      <span class="dot" :class="streaming ? 'running' : 'done'" />
      {{ streaming ? '正在输出…' : '已输出' }}
    </template>
    <!-- 思考过程:灰色文字,正文上方 -->
    <div v-if="think && think.text" class="thought-text round-think">
      <span v-for="(line, i) in thinkLines" :key="i" class="think-line">
        {{ line }}
        <span v-if="think.open && i === thinkLines.length - 1" class="stream-cursor" />
        <br v-if="i < thinkLines.length - 1" />
      </span>
    </div>
    <!-- 正文 -->
    <div class="step-markdown round-body">
      <MdBlocks
        v-for="(b, bi) in blocks"
        :key="bi"
        :block="b"
        :pk="`${pk}-${bi}`"
        :streaming="seg.open"
        :cursor-at-end="seg.open && bi === blocks.length - 1"
        :on-open-path="onOpenPath"
      />
      <span v-if="seg.open && blocks.length === 0" class="stream-cursor" />
    </div>
  </StepCard>
</template>
