<script setup lang="ts">
import { ref, computed } from 'vue';
import { copyText } from '../utils/clipboard';
import { CloseIcon, RunIcon } from './icons';
import HtmlPreview from './HtmlPreview.vue';
import Portal from './Portal.vue';

const props = defineProps<{
  code: string;
  lang?: string;
  /** 是否正在流式生成(生成期间自动滚动到底部,不弹窗) */
  streaming?: boolean;
}>();

/** 内联内容区默认显示的最大行数 */
const MAX_INLINE_LINES = 5;

/** 是否为 HTML 代码块(可提供预览) */
const isHtmlLang = (lang?: string) => {
  const l = (lang || '').trim().toLowerCase();
  return l === 'html' || l === 'htm';
};

/** 代码块:完整渲染,默认 5 行高度;超高时悬停变暗引导、点击弹出完整代码 */
const linesArr = computed(() => props.code.split('\n'));
const lines = computed(() => linesArr.value.length);
const chars = computed(() => props.code.length);
const viewerOpen = ref(false);
const previewOpen = ref(false);
const copied = ref(false);

/* 超过 5 行视为折叠:悬停引导 + 点击弹窗 */
const collapsible = computed(() => lines.value > MAX_INLINE_LINES);
const showGuide = computed(() => collapsible.value && !props.streaming);

const handleCopy = async () => {
  try {
    await copyText(props.code);
    copied.value = true;
    window.setTimeout(() => (copied.value = false), 1500);
  } catch {
    /* ignore */
  }
};

const handleRun = () => {
  previewOpen.value = true;
};

const handleBodyClick = () => {
  if (showGuide.value) viewerOpen.value = true;
};

const codeLineViews = computed(() =>
  linesArr.value.map((ln, i) => (
    {
      no: i + 1,
      text: ln || ' ',
    }
  ))
);
</script>

<template>
  <figure class="codeblock">
    <figcaption class="code-head">
      <span class="code-lang">{{ lang || 'code' }}</span>
      <span class="code-meta">{{ lines }} 行 · {{ chars }} 字</span>
      <span class="code-head-spacer" />
      <button
        v-if="!streaming && isHtmlLang(lang)"
        class="code-copy"
        @click.stop="handleRun"
        title="运行并预览 HTML"
        aria-label="运行并预览 HTML"
      >
        <RunIcon />
        运行
      </button>
      <button
        v-if="!streaming"
        class="code-copy"
        :class="{ copied }"
        @click.stop="handleCopy"
        :title="copied ? '已复制' : '复制代码'"
        :aria-label="copied ? '已复制' : '复制代码'"
      >
        {{ copied ? '已复制' : '复制' }}
      </button>
    </figcaption>
    <div
      class="code-body"
      :class="{ collapsible: showGuide }"
      @click="handleBodyClick"
      :title="showGuide ? '点击查看完整代码' : undefined"
    >
      <div class="code-scroll">
        <div v-for="ln in codeLineViews" :key="ln.no" class="code-line">
          <span class="ln">{{ ln.no }}</span>
          <span class="lc">{{ ln.text }}</span>
        </div>
      </div>
      <div v-if="showGuide" class="code-guide">
        <span>点击查看完整代码 · 共 {{ lines }} 行</span>
      </div>
    </div>
  </figure>

  <Portal v-if="viewerOpen">
    <div class="overlay" @click="viewerOpen = false">
      <div class="dialog code-viewer" @click.stop>
        <div class="dialog-head">
          <span>{{ lang || 'code' }} · {{ lines }} 行 · {{ chars }} 字</span>
          <div style="display: flex; align-items: center; gap: 4px">
            <button
              v-if="isHtmlLang(lang)"
              class="code-copy"
              @click="handleRun"
              title="运行并预览 HTML"
              aria-label="运行并预览 HTML"
            >
              <RunIcon />
              运行
            </button>
            <button
              class="code-copy"
              :class="{ copied }"
              @click="handleCopy"
              :title="copied ? '已复制' : '复制代码'"
              :aria-label="copied ? '已复制' : '复制代码'"
            >
              {{ copied ? '已复制' : '复制' }}
            </button>
            <button class="icon-btn" aria-label="关闭" @click="viewerOpen = false">
              <CloseIcon />
            </button>
          </div>
        </div>
        <div class="code-viewer-body scroll">
          <div v-for="ln in codeLineViews" :key="ln.no" class="code-line">
            <span class="ln">{{ ln.no }}</span>
            <span class="lc">{{ ln.text }}</span>
          </div>
        </div>
      </div>
    </div>
  </Portal>

  <HtmlPreview
    v-if="previewOpen"
    title="HTML 预览"
    :html="code"
    :on-close="() => (previewOpen = false)"
  />
</template>
