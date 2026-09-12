<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { Seg } from '../types';
import { markdownToBlocksIncremental, type MarkdownParseCache } from '../utils/markdown';
import { StepChevronIcon, ThinkIcon } from './icons';
import MdBlocks from './MdBlocks.vue';

const props = defineProps<{
  seg: Extract<Seg, { type: 'text' }>;
  /** 思考段(可选):折叠为一行「思考过程」(流式中展开,思考结束自动折叠) */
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

/* 最终答案回合的思考:流式中展开(思考内容全程可见),思考结束自动折叠;用户可点击头部切换。
 * 与 ThinkingStep 一致——数据层 seg.open 收 false 即视为思考完成。 */
const thinkStreaming = computed(() => !!props.think?.open);
const thinkOpen = ref(thinkStreaming.value);
watch(thinkStreaming, (s) => {
  thinkOpen.value = s;
});

/* 流式中思考区自动滚动到底部(内容持续追加) */
const thinkRef = ref<HTMLDivElement | null>(null);
watch(
  [() => props.think?.text, () => props.think?.open],
  () => {
    if (props.think?.open && thinkRef.value) {
      thinkRef.value.scrollTop = thinkRef.value.scrollHeight;
    }
  },
  { flush: 'post' }
);
</script>

<template>
  <div class="final-answer">
    <!-- 复用 .bubble.ai 样式:weak-card 背景 + 宽松内边距与行高 -->
    <div class="bubble ai">
      <!-- 思考过程(最终答案回合):一行折叠头——流式中自动展开(思考内容全程可见),
           思考结束自动折叠,点击头部可再展开 -->
      <div v-if="think && think.text" class="final-think" :class="{ open: thinkOpen }">
        <button class="final-think-head" :aria-expanded="thinkOpen" @click="thinkOpen = !thinkOpen">
          <span class="final-think-icon"><ThinkIcon /></span>
          <span class="final-think-label">思考过程</span>
          <span class="step-meta ml-auto">
            <span class="dot" :class="thinkStreaming ? 'running' : 'done'" />
            {{ thinkStreaming ? '思考中…' : '已输出' }}
          </span>
          <StepChevronIcon class="final-think-chevron" />
        </button>
        <div class="final-think-body">
          <div class="overflow-hidden min-h-0">
            <div class="thought-text final-think-text" ref="thinkRef">
              <span v-for="(line, i) in thinkLines" :key="i" class="think-line">
                {{ line }}
                <span v-if="think.open && i === thinkLines.length - 1" class="stream-cursor" />
                <br v-if="i < thinkLines.length - 1" />
              </span>
            </div>
          </div>
        </div>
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
