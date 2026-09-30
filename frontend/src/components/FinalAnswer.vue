<script setup lang="ts">
import { computed } from 'vue';
import type { Seg } from '../types';
import { markdownToBlocksIncremental, type MarkdownParseCache } from '../utils/markdown';
import MdBlocks from './MdBlocks.vue';

const props = defineProps<{
  seg: Extract<Seg, { type: 'text' }>;
  pk: string;
  onOpenPath: (path: string) => void;
  /** 嵌在「回复卡片」内:不要自带气泡外壳(背景/边框/内边距由卡片提供) */
  plain?: boolean;
}>();

/** 最终答案正文(最后一段正文 / 当前轮正文)。
 * 外层「回复卡片」提供背景与内边距时传 plain(去掉自带气泡外壳);
 * 过程弹层里仍用自带外壳的气泡。 */
const streaming = computed(() => props.seg.open);
/* 增量解析缓存:流式播放时文本前缀单调增长,复用前面已稳定的块,
 * 避免每帧对完整文本重新 split + 正则解析(见 markdownToBlocksIncremental) */
let mdCache: MarkdownParseCache | null = null;
const blocks = computed(() => {
  const res = markdownToBlocksIncremental(props.seg.text, mdCache);
  mdCache = res.cache;
  return res.blocks;
});
</script>

<template>
  <div class="final-answer">
    <!-- 复用 .bubble.ai 样式:weak-card 背景 + 宽松内边距与行高 -->
    <div class="bubble ai" :class="{ plain }">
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
