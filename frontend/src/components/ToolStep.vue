<script setup lang="ts">
import { ref, computed } from 'vue';
import type { Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { formatDuration } from '../utils/duration';
import { toolArgsSummary } from '../utils/toolArgs';
import { describeToolCall } from '../utils/toolDesc';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';
import TextPreview from './TextPreview.vue';
import Portal from './Portal.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

const props = defineProps<{ seg: ToolSeg; /** 紧凑时间线行(执行过程折叠块内) */ compact?: boolean }>();

/** 工具调用用时格式化 */
function fmtDur(s: ToolSeg): string {
  if (typeof s.durMs !== 'number') return '—';
  return formatDuration(s.durMs, true);
}

function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

const name = computed(() => props.seg.label || toolLabel(props.seg.tool));
/* 默认折叠(展开看参数/结果);运行中保持头部展示状态 */
const open = ref(false);

const stateText = computed(
  () =>
    props.seg.status === 'running'
      ? '运行中…'
      : props.seg.status === 'done'
        ? `完成 · ${fmtDur(props.seg)}`
        : props.seg.status === 'denied'
          ? '已拒绝'
          : props.seg.status === 'interrupted'
            ? '已中断'
            : '失败'
);
const dotClass = computed(
  () =>
    props.seg.status === 'running'
      ? 'running'
      : props.seg.status === 'done'
        ? 'done'
        : props.seg.status === 'denied'
          ? 'denied'
          : 'error'
);
const showArgs = computed(() => !!props.seg.args && props.seg.args !== '{}');
const showResult = computed(() => !!props.seg.result);
const showFiles = computed(() => !!props.seg.attachments && props.seg.attachments.length > 0);

/** 单行参数摘要(点开展开可见完整参数与结果) */
const previewText = computed(() => toolArgsSummary(props.seg.args) || undefined);

/** 展开后的参数描述(一句话 + 中文标签明细;解析不了则回落到原始 JSON) */
const desc = computed(() => describeToolCall(props.seg.tool, props.seg.args));

/**
 * 头部标题:优先「动作 + 对象」的短句(读取 a.go 文件 / 查看 src 目录),
 * 参数解析不出来时才回落到工具中文名。折叠着的工具条仍是纯工具名,不受影响。
 */
const titleParts = computed(() => desc.value?.title ?? []);

/** 结果是否被气泡截断(完整输出已落盘,可按 resultPath 取回) */
const resultTruncated = computed(
  () => !!props.seg.resultPath && (props.seg.resultChars || 0) > [...(props.seg.result || '')].length
);

/** 完整输出预览层:内容直接来自后端 ReadTextPreview(复用气泡路径的预览样式) */
const fullPreview = ref<{ title: string; content: string; truncated: boolean } | null>(null);
const previewBusy = ref(false);

async function openFullResult() {
  const path = props.seg.resultPath;
  if (!path || previewBusy.value) return;
  const go = window.go;
  if (!go?.main?.App?.ReadTextPreview) return;
  previewBusy.value = true;
  try {
    const res = await go.main.App.ReadTextPreview(path);
    if (res.error || typeof res.content !== 'string') return;
    fullPreview.value = {
      title: path.split(/[\\/]/).pop() || path,
      content: res.content,
      truncated: res.truncated,
    };
  } finally {
    previewBusy.value = false;
  }
}
</script>

<template>
  <StepCard class-name="tool" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ToolIcon /></template>
    <template #label>
      <span v-if="titleParts.length" class="tool-title">
        <template v-for="(p, i) in titleParts" :key="i">
          <code v-if="p.code" class="tool-title-arg">{{ p.t }}</code>
          <template v-else>{{ p.t }}</template>
        </template>
      </span>
      <code v-else class="tool-name">{{ name }}</code>
    </template>
    <template v-if="previewText" #preview>{{ previewText }}</template>
    <template #meta>
      <span class="dot status-dot" :class="dotClass" />
      {{ stateText }}
    </template>
    <template v-if="showArgs">
      <div class="tool-params">
        <div class="mini-label">参数</div>
        <template v-if="desc">
          <p class="param-sentence">
            <template v-for="(p, i) in desc.parts" :key="i">
              <code v-if="p.code" class="param-code">{{ p.t }}</code>
              <span v-else>{{ p.t }}</span>
            </template>
          </p>
          <dl v-if="desc.rows.length" class="param-rows">
            <template v-for="r in desc.rows" :key="r.label">
              <dt>{{ r.label }}</dt>
              <dd v-if="r.block"><pre><code>{{ r.value }}</code></pre></dd>
              <dd v-else>{{ r.value }}</dd>
            </template>
          </dl>
          <details class="param-raw">
            <summary>原始参数</summary>
            <pre><code>{{ seg.args }}</code></pre>
          </details>
        </template>
        <pre v-else><code>{{ seg.args }}</code></pre>
      </div>
    </template>
    <template v-if="showResult">
      <div class="tool-result">
        <div class="result-head">
          <div class="mini-label">结果</div>
          <button v-if="resultTruncated" class="result-open" :disabled="previewBusy" @click="openFullResult">
            {{ previewBusy ? '打开中…' : '查看完整输出' }}
          </button>
        </div>
        <pre class="result-text">{{ seg.result }}</pre>
      </div>
    </template>
    <template v-if="showFiles">
      <div class="tool-result">
        <div class="mini-label">附件</div>
        <div class="tool-files">
          <span v-for="a in seg.attachments" :key="a.path" class="tool-file" :title="a.path">
            📎 {{ a.name }} ({{ fmtSize(a.size) }})
          </span>
        </div>
      </div>
    </template>
    <div v-if="!showArgs && !showResult && !showFiles" class="tool-empty">
      {{ seg.status === 'running' ? '正在执行…' : '无输入输出' }}
    </div>
  </StepCard>
  <Portal v-if="fullPreview">
    <TextPreview
      :title="fullPreview.title"
      :content="fullPreview.content"
      :truncated="fullPreview.truncated"
      :onClose="() => (fullPreview = null)"
    />
  </Portal>
</template>
