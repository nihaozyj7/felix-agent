<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue';
import { ThinkIcon } from './icons';
import StepCard from './StepCard.vue';

/**
 * 思考过程块(正文区,按段序落在它真实发生的位置)。三种形态:
 *
 *  1. 思考进行中:正常展开的卡片,想到哪显示到哪(限高内滚动并自动跟随);
 *  2. 思考结束:收成一枚灯泡图标——不占一整行、不带摘要文字,
 *     点开才展开全文,再点收起;
 *  3. 详情时间线里(detail):默认收起成一行「思考过程 · 字数」的头部,
 *     点开才在当前位置展开全文——那里要能一眼扫过整轮的时间顺序,
 *     十几段思考全铺开会把工具调用挤散。
 *
 * 目的是让正文始终是气泡的视觉主角:思考过程是「想看时能查」的入口,而不是常驻版面的一块。
 */
const props = defineProps<{
  text: string;
  streaming: boolean;
  /** 完成后 meta 显示的分段信息(如「第 1/3 段」;空则显示「已思考」) */
  roundInfo?: string;
  /** 紧凑时间线行(执行过程折叠块内) */
  compact?: boolean;
  /** 位于气泡最下方(正在思考的那一段):与上方内容留出间距,而不是给下方留间距 */
  afterBody?: boolean;
  /** 位于工具条的展开详情(时间线)里:默认收起成一行「思考过程 · 字数」的头部,
   *  点开才在当前位置展开全文;也不收成灯泡(那里要能对着工具调用逐条扫过去) */
  detail?: boolean;
}>();

/** 字数(展开态 meta 展示,长文本折成 1.2k 字) */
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

/* 展开状态:思考中默认展开(灰色正文实时可见);思考一结束自动收成灯泡图标。
 * 详情时间线(detail)里一律默认收起——十几段思考全铺开会把工具调用挤散,也没人逐字看。 */
const open = ref(props.streaming);
watch(
  () => props.streaming,
  (s) => {
    open.value = s;
  }
);

/** 折叠态(思考已结束且未点开):渲染成一枚灯泡图标(位置随内容序列,正文前/正文后都可能在)。
 *  详情时间线里不缩成灯泡,而是保留一行可展开的头部(与工具调用行同一种形态)。 */
const bulb = computed(() => !props.streaming && !open.value && !props.detail);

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
  <div class="round-think" :class="{ 'is-bulb': bulb, 'is-after': afterBody, 'is-detail': detail }">
    <!-- 思考结束:只剩一枚灯泡,点开看全文 -->
    <button
      v-if="bulb"
      type="button"
      class="think-bulb"
      :aria-label="`查看思考过程(${charText})`"
      :title="`查看思考过程 · ${charText}`"
      @click="open = true"
    >
      <ThinkIcon />
    </button>

    <!-- 思考中 / 已点开:展开的思考卡片 -->
    <StepCard
      v-else
      class-name="thought"
      :compact="compact"
      :open="open"
      :on-toggle="() => (open = !open)"
    >
      <template #icon><ThinkIcon /></template>
      <template #label>思考过程</template>
      <template #meta>
        <span class="dot" :class="streaming ? 'running' : 'done'" />
        {{ streaming ? '思考中…' : doneMeta }}
      </template>
      <!-- 思考正文:整段单文本节点渲染(流式时每帧只更新一个文本节点,不再逐行建 span) -->
      <div
        v-if="showBody"
        ref="bodyRef"
        class="thought-text"
        :class="{ 'thought-full': !streaming }"
      >{{ text }}<span v-if="streaming" class="stream-cursor" /></div>
    </StepCard>
  </div>
</template>
