<script setup lang="ts">
import { computed } from 'vue';
import type { Seg } from '../types';
import { markdownToBlocksIncremental, type MarkdownParseCache } from '../utils/markdown';
import MdBlocks from './MdBlocks.vue';

const props = defineProps<{
  seg: Extract<Seg, { type: 'text' }>;
  /** 思考段(可选):灰色显示在正文上方 */
  think?: Extract<Seg, { type: 'think' }>;
  pk: string;
  onOpenPath: (path: string) => void;
}>();

/** 最终答案气泡(最后一段正文;始终展开,不做卡片) */
const streaming = computed(() => props.seg.open);
/* 增量解析缓存:流式播放时文本前缀单调增长,复用前面已稳定的块,
 * 避免每帧对完整文本重新 split + 正则解析(见 markdownToBlocksIncremental) */
let mdCache: MarkdownParseCache | null = null;
const blocks = computed(() => {
  const res = markdownToBlocksIncremental(props.seg.text, mdCache);
  mdCache = res.cache;
  return res.blocks;
});
const thinkLines = computed(() => (props.think?.text ?? '').split('\n'));
</script>

<template>
  <div class="final-answer">
    <!-- 复用 .bubble.ai 样式:weak-card 背景 + 宽松内边距与行高 -->
    <div class="bubble ai">
      <!-- 思考过程:灰色文字,正文上方 -->
      <div v-if="think && think.text" class="thought-text final-think">
        <span v-for="(line, i) in thinkLines" :key="i" class="think-line">
          {{ line }}
          <span v-if="think.open && i === thinkLines.length - 1" class="stream-cursor" />
          <br v-if="i < thinkLines.length - 1" />
        </span>
      </div>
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
