<script setup lang="ts">
import { computed, ref } from 'vue';
import type { Block, Seg } from '../types';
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

/* ---------- 超长正文折叠 ----------
 * 单条正文超过 2 万字时,一次挂载实测 13530 DOM / 136ms(1854 个块),而长任务
 * 日志里 `msgs ≤ 14` 占多数 —— 卡的不是消息条数,是单条太长,虚拟滚动管不到它。
 * 折叠按「块」切:默认只挂载覆盖首屏的一批,其余点「展开」后才挂。
 * 不删任何内容 —— 展开后与折叠前完全一致,只是把挂载推迟到用户真的要读的时候。 */
/** 触发折叠的门槛:正文字符数或块数任一超过 */
const FOLD_CHARS = 20000;
const FOLD_BLOCKS = 120;
/** 折叠时至少展示的正文量(字符)与最少块数(保证首屏不是空的) */
const HEAD_CHARS = 4000;
const HEAD_BLOCKS = 8;

const totalChars = computed(() => props.seg.text.length);
const foldable = computed(
  () => !streaming.value && (totalChars.value > FOLD_CHARS || blocks.value.length > FOLD_BLOCKS)
);
const expanded = ref(false);

/** 单个块的字符量(估算「还剩多少没展示」;hr 之类没有正文记 0) */
function blockChars(b: Block): number {
  switch (b.type) {
    case 'ul':
      return b.items.reduce((n, it) => n + it.length, 0);
    case 'table':
      return (
        b.headers.join('').length + b.rows.reduce((n, r) => n + r.join('').length, 0)
      );
    case 'hr':
      return 0;
    default:
      /* p / h1-h4 / quote / code 都有 text */
      return b.text.length;
  }
}

/** 实际挂载的块:折叠时累计到 HEAD_CHARS(至少 HEAD_BLOCKS 块)为止 */
const shown = computed<Block[]>(() => {
  const all = blocks.value;
  if (!foldable.value || expanded.value) return all;
  let chars = 0;
  let i = 0;
  for (; i < all.length; i++) {
    if (i >= HEAD_BLOCKS && chars >= HEAD_CHARS) break;
    chars += blockChars(all[i]);
  }
  return all.slice(0, Math.max(1, i));
});

const hiddenBlocks = computed(() => blocks.value.length - shown.value.length);
const hiddenChars = computed(() => {
  let n = 0;
  for (const b of shown.value) n += blockChars(b);
  return Math.max(0, totalChars.value - n);
});

const rootRef = ref<HTMLElement | null>(null);

/** 折叠/展开会一次性增删上千 px,先把外层滚动容器的视口锁住
 *  (事件名与 MessageList / RoundBlock 约定一致),否则视口会被带走。 */
function toggleFold(): void {
  let n = rootRef.value?.parentElement ?? null;
  while (n) {
    const oy = getComputedStyle(n).overflowY;
    if (oy === 'auto' || oy === 'scroll') {
      n.dispatchEvent(new CustomEvent('felix-detail-toggle'));
      break;
    }
    n = n.parentElement;
  }
  expanded.value = !expanded.value;
}
</script>

<template>
  <div class="final-answer" ref="rootRef">
    <!-- 复用 .bubble.ai 样式:weak-card 背景 + 宽松内边距与行高 -->
    <div class="bubble ai" :class="{ plain }">
      <MdBlocks
        v-for="(b, bi) in shown"
        :key="bi"
        :block="b"
        :pk="`${pk}-${bi}`"
        :streaming="streaming"
        :cursor-at-end="streaming && bi === shown.length - 1"
        :on-open-path="onOpenPath"
      />
      <span v-if="streaming && blocks.length === 0" class="stream-cursor" />
      <!-- 超长正文的折叠条:说明还剩多少没展开,一键展开/收起(内容不删) -->
      <div v-if="foldable" class="fold-bar">
        <button type="button" class="fold-toggle" @click="toggleFold">
          {{ expanded ? '收起长正文' : `展开其余 ${hiddenBlocks} 块` }}
        </button>
        <span class="fold-note">
          正文 {{ totalChars }} 字 · {{ blocks.length }} 块<template v-if="!expanded">,已折叠 {{ hiddenChars }} 字未挂载</template>
        </span>
      </div>
    </div>
  </div>
</template>
