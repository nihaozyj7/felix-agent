<script setup lang="ts">
import { ref, computed, watch, nextTick, onBeforeUnmount } from 'vue';
import { ThinkIcon } from './icons';
import StepCard from './StepCard.vue';
import { animateSizeFrom, bubbleBox, captureSize, growHeight, reduceMotion } from '../utils/layoutMorph';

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
 *
 * 灯泡↔卡片的切换是「卸载一棵、挂上另一棵」,单纯换 DOM 会让高度与气泡宽度瞬间跳变
 * (下方正文整体位移),所以两个方向都带过渡:
 *  - 灯泡 → 卡片:卡片挂载后在同一帧压到 0 高再长到自然高度,下方内容被推着走;
 *  - 卡片 → 灯泡:高度先收拢,播完才换成灯泡并卸载卡片。
 * 气泡宽度由外层 fit-content 列决定,单独由 layoutMorph 的宽度过渡接管。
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
  /** 无正文可显示时的折叠形态:灯泡后面跟一行截断的思考正文(顶替缺失的正文),
   *  点开原位展开全文。只用于「思考结束、本块没写正文就直接调工具」的那一块。 */
  preview?: boolean;
}>();

/** 字数(展开态 meta 展示,长文本折成 1.2K 字) */
const charText = computed(() => {
  const n = props.text.length;
  return n >= 1000 ? `${+(n / 1000).toFixed(1)}K 字` : `${n} 字`;
});

/** 折叠态预览行文本:思考正文压成单行(空白折叠),截断交给 CSS。
 *
 *  **必须在 JS 里截到短长度**,不能只靠 CSS 的 max-width + ellipsis:预览行是 nowrap,
 *  它的 min-content 等于整段思考的宽度;而 CSS 的 max-width 写的是 min(30em, 100%),
 *  里面的百分比在「父级宽度未定」(气泡是 w-fit)时无法解析,整条声明在 intrinsics
 *  计算阶段被丢弃 —— 于是上千字的思考把 min-content 顶到几十万 px,一路经由 flex 的
 *  min-width:auto 把整条消息、消息区撑爆(实测 44 万 px 宽,横向溢出后整页错位,
 *  滚动时随渲染窗口变化忽宽忽窄,就是用户看到的「闪烁」)。
 *  截到 120 字后 min-content 只有几百 px,CSS 的 max-width 仍负责视觉截断。 */
const PREVIEW_MAX_CHARS = 120;
const previewText = computed(() =>
  props.text.replace(/\s+/g, ' ').trim().slice(0, PREVIEW_MAX_CHARS)
);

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

/** 呈现形态:card = 思考卡片;bulb = 收成正文里的那枚灯泡。
 *  详情时间线里永远是 card(那里不缩成灯泡,保留一行可展开的头部)。 */
const mode = ref<'card' | 'bulb'>(props.streaming || props.detail ? 'card' : 'bulb');
/** 折叠态(思考已结束且未点开):渲染成一枚灯泡图标(位置随内容序列,正文前/正文后都可能在) */
const bulb = computed(() => mode.value === 'bulb');
/** 实时卡片(思考进行中、且不在详情时间线里):不渲染头部标题行——
 *  「思考过程 · 思考中…」与工具条尾部的执行态重复,正文本身就是最好的说明。
 *  思考一结束就收成灯泡,所以这里也不缺收起入口。 */
const headless = computed(() => !props.detail && props.streaming);

const bodyRef = ref<HTMLDivElement | null>(null);
/** 根元素(灯泡 ↔ 卡片过渡作用在它身上:高度从 0 长出来 / 收回去) */
const rootRef = ref<HTMLElement | null>(null);
/** 灯泡 ↔ 卡片过渡的收尾定时器 */
let modeTimer = 0;
const CARD_MS = 240;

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

/** 灯泡 → 卡片:挂载卡片后从 0 高度长到自然高度,气泡宽度同步过渡 */
async function expandCard() {
  if (mode.value === 'card') {
    open.value = true;
    return;
  }
  window.clearTimeout(modeTimer);
  modeTimer = 0;
  const box = bubbleBox(rootRef.value);
  const from = captureSize(box);
  mode.value = 'card';
  open.value = true;
  await nextTick();
  /* 同一帧内(尚未绘制)把卡片压到 0 高再长出来:不能等下一帧,否则会先闪一帧完整卡片 */
  growHeight(rootRef.value, CARD_MS);
  animateSizeFrom(box, from);
}

/** 卡片 → 灯泡:高度先收拢(下方正文跟着平滑上移),播完才换成灯泡并卸载卡片 */
function collapseToBulb() {
  if (mode.value === 'bulb') return;
  window.clearTimeout(modeTimer);
  modeTimer = 0;
  const el = rootRef.value;
  const box = bubbleBox(el);
  const finish = () => {
    /* 灯泡与卡片占的版面高度不同(卡片带下外边距、灯泡是浮动),换形态这一步的高度差
     * 交给气泡列自己的高度过渡吸收 */
    const from = captureSize(box);
    mode.value = 'bulb';
    open.value = false;
    /* 换形态与清内联高度必须在同一帧完成:卡片卸载后高度交还给灯泡(否则会留一个 0 高盒子) */
    void nextTick().then(() => {
      const node = rootRef.value;
      if (node) {
        node.style.height = '';
        node.style.transition = '';
        node.style.overflow = '';
      }
      animateSizeFrom(box, from, { height: true });
    });
  };
  if (!el || reduceMotion()) {
    finish();
    return;
  }
  el.style.overflow = 'hidden';
  el.style.height = `${el.scrollHeight}px`;
  void el.offsetHeight; // 强制 reflow:让当前高度成为过渡的起点
  el.style.transition = `height ${CARD_MS}ms var(--ease-out-soft)`;
  el.style.height = '0px';
  modeTimer = window.setTimeout(() => {
    modeTimer = 0;
    finish();
  }, CARD_MS + 20);
}

/** 头部点击:思考中 / 详情时间线里只切卡片内部(那层自带高度过渡);其余情况在灯泡与卡片之间换形态 */
function onToggle() {
  window.clearTimeout(modeTimer);
  modeTimer = 0;
  if (props.streaming || props.detail) {
    open.value = !open.value;
    return;
  }
  if (mode.value === 'bulb') void expandCard();
  else collapseToBulb();
}

/* 思考开始/结束:开始时直接展开;结束时收成灯泡(带过渡,详情时间线里则只收起卡片内部) */
watch(
  () => props.streaming,
  (s) => {
    if (s) {
      window.clearTimeout(modeTimer);
      modeTimer = 0;
      mode.value = 'card';
      open.value = true;
      return;
    }
    if (props.detail) {
      open.value = false;
      return;
    }
    collapseToBulb();
  }
);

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
  if (modeTimer) window.clearTimeout(modeTimer);
});
</script>

<template>
  <div
    ref="rootRef"
    class="round-think"
    :class="{ 'is-bulb': bulb, 'is-after': afterBody, 'is-detail': detail }"
  >
    <!-- 思考结束:只剩一枚灯泡,点开看全文。
         本块没有正文时(思考完直接调工具)灯泡后面接一行截断的思考正文:
         让它顶替缺失的正文占住位置,点开仍是原位展开的全文卡片。 -->
    <button
      v-if="bulb && preview"
      type="button"
      class="think-bulb think-bulb-preview"
      :aria-label="`展开思考过程全文(${charText})`"
      :title="`展开思考过程全文 · ${charText}`"
      @click="expandCard"
    >
      <span class="think-bulb-icon"><ThinkIcon /></span>
      <span class="think-preview-text">{{ previewText }}</span>
      <span class="think-preview-meta">{{ charText }}</span>
    </button>
    <button
      v-else-if="bulb"
      type="button"
      class="think-bulb"
      :aria-label="`查看思考过程(${charText})`"
      :title="`查看思考过程 · ${charText}`"
      @click="expandCard"
    >
      <ThinkIcon />
    </button>

    <!-- 思考中 / 已点开:展开的思考卡片 -->
    <StepCard
      v-else
      class-name="thought"
      :compact="compact"
      :headless="headless"
      :open="open"
      :on-toggle="onToggle"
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
