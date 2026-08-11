<script setup lang="ts">
import { computed } from 'vue';
import type { Seg } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import MdBlocks from './MdBlocks.vue';

const props = defineProps<{
  seg: Extract<Seg, { type: 'text' }>;
  pk: string;
  onOpenPath: (path: string) => void;
}>();

/** 最终答案气泡(最后一段正文;始终展开,不做卡片) */
const streaming = computed(() => props.seg.open);
const blocks = computed(() => markdownToBlocks(props.seg.text));
</script>

<template>
  <div class="final-answer">
    <!-- 复用 .bubble.ai 样式:weak-card 背景 + 宽松内边距与行高 -->
    <div class="bubble ai">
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
  </div>
</template>
