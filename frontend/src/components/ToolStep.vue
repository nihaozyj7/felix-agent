<script setup lang="ts">
import { ref, computed } from 'vue';
import type { Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { formatDuration } from '../utils/duration';
import { toolArgsSummary } from '../utils/toolArgs';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';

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
</script>

<template>
  <StepCard class-name="tool" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ToolIcon /></template>
    <template #label><code class="tool-name">{{ name }}</code></template>
    <template v-if="previewText" #preview>{{ previewText }}</template>
    <template #meta>
      <span class="dot status-dot" :class="dotClass" />
      {{ stateText }}
    </template>
    <template v-if="showArgs">
      <div class="tool-params">
        <div class="mini-label">参数</div>
        <pre><code>{{ seg.args }}</code></pre>
      </div>
    </template>
    <template v-if="showResult">
      <div class="tool-result">
        <div class="mini-label">结果</div>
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
</template>
