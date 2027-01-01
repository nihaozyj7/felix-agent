<script lang="ts">
import hljs from 'highlight.js/lib/core';
import javascript from 'highlight.js/lib/languages/javascript';
import typescript from 'highlight.js/lib/languages/typescript';
import python from 'highlight.js/lib/languages/python';
import go from 'highlight.js/lib/languages/go';
import json from 'highlight.js/lib/languages/json';
import xml from 'highlight.js/lib/languages/xml';
import css from 'highlight.js/lib/languages/css';
import bash from 'highlight.js/lib/languages/bash';
import sql from 'highlight.js/lib/languages/sql';
for (const [name, grammar] of Object.entries({ javascript, typescript, python, go, json, xml, css, bash, sql })) hljs.registerLanguage(name, grammar);
</script>
<script setup lang="ts">
import ViewerShell from './ViewerShell.vue';
import { ref, computed } from 'vue';
import { copyText } from '../utils/clipboard';
import { RunIcon } from '../components/icons';
import { useViewer } from './session';

const props = withDefaults(
  defineProps<{
    code: string;
    lang?: string;
    /** 是否正在流式生成(生成期间自动滚动到底部,不弹窗) */
    streaming?: boolean;
    /** 是否允许超过 20 行时折叠(弹层内全文阅读场景传 false) */
    expandable?: boolean;
  }>(),
  /* 布尔 prop 未传时 Vue 会 cast 成 false,这里必须显式给默认值 true */
  { expandable: true }
);

/** 气泡内直接显示的最大行数;超过则在气泡里不渲染代码内容,只留入口 */
const MAX_INLINE_LINES = 20;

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
const closeViewer = () => {
  viewerOpen.value = false;
};
const { ViewerHost, open } = useViewer();
const copied = ref(false);

/* 超过 20 行视为折叠:气泡内不显示代码,点击弹出层查看 */
const collapsible = computed(() => props.expandable && lines.value > MAX_INLINE_LINES);
/* 生成期间仍显示内容(边生成边看),生成结束且超限才折叠 */
const folded = computed(() => collapsible.value && !props.streaming);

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
  open({ kind: 'html', title: 'HTML 预览', html: props.code });
};

const handleBodyClick = () => {
  if (folded.value) viewerOpen.value = true;
};

const codeLineViews = computed(() =>
  linesArr.value.map((ln, i) => (
    {
      no: i + 1,
      text: ln || ' ',
      html: !props.streaming && props.lang && chars.value < 50000 && ln.length < 2000 && hljs.getLanguage(props.lang)
        ? hljs.highlight(ln, { language: props.lang }).value : '',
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
      :class="{ folded }"
      @click="handleBodyClick"
      :title="folded ? '点击查看完整代码' : undefined"
    >
      <template v-if="folded">
        <div class="code-collapsed">
          <span>代码已折叠 · 共 {{ lines }} 行</span>
          <button class="code-copy" @click.stop="viewerOpen = true">查看代码</button>
        </div>
      </template>
      <div v-else class="code-scroll">
        <div v-for="ln in codeLineViews" :key="ln.no" class="code-line">
          <span class="ln">{{ ln.no }}</span>
          <span v-if="ln.html" class="lc" v-html="ln.html" /><span v-else class="lc">{{ ln.text }}</span>
        </div>
      </div>
    </div>
  </figure>

  <ViewerShell v-if="viewerOpen" panel-class="code-viewer" :title="`${lang || 'code'} · ${lines} 行 · ${chars} 字`" close-label="关闭" @close="closeViewer">
    <template #actions>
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
    </template>
    <div class="code-viewer-body scroll">
      <div v-for="ln in codeLineViews" :key="ln.no" class="code-line">
        <span class="ln">{{ ln.no }}</span>
        <span v-if="ln.html" class="lc" v-html="ln.html" /><span v-else class="lc">{{ ln.text }}</span>
      </div>
    </div>
  </ViewerShell>

  <ViewerHost />
</template>
