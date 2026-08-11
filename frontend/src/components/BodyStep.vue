<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import type { Seg } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { BodyIcon } from './icons';
import StepCard from './StepCard.vue';
import MdBlocks from './MdBlocks.vue';

const props = defineProps<{
  seg: Extract<Seg, { type: 'text' }>;
  pk: string;
  onOpenPath: (path: string) => void;
}>();

function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

/* 流式中展开,播完(streaming=false)自动折叠;用户可手动点击头部切换 */
const streaming = computed(() => props.seg.open);
const open = ref(streaming.value);
watch(streaming, (s) => {
  open.value = s;
});

const blocks = computed(() => markdownToBlocks(props.seg.text));
</script>

<template>
  <StepCard class-name="body-step" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><BodyIcon /></template>
    <template #label>正文内容</template>
    <template v-if="seg.text" #preview>{{ truncate(seg.text, 30) }}</template>
    <template #meta>
      <span class="dot" :class="streaming ? 'running' : 'done'" />
      {{ streaming ? '正在输出…' : '已输出' }}
    </template>
    <div class="step-markdown">
      <MdBlocks
        v-for="(b, bi) in blocks"
        :key="bi"
        :block="b"
        :pk="`${pk}-${bi}`"
        :streaming="streaming"
        :cursor-at-end="streaming && bi === blocks.length - 1"
        :on-open-path="onOpenPath"
      />
      <span v-if="streaming && blocks.length === 0" class="stream-cursor" />
    </div>
  </StepCard>
</template>
