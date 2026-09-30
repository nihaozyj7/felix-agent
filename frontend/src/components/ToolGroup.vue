<script setup lang="ts">
import { ref, computed } from 'vue';
import type { Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { toolArgsSummary } from '../utils/toolArgs';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;
type ThinkSeg = Extract<Seg, { type: 'think' }>;

const props = defineProps<{
  segs: ToolSeg[];
  /** 被聚合进本组的中间思考段(紧凑模式跨思考段合并同类工具时收集;展开时显示) */
  thinks?: ThinkSeg[];
  /** 紧凑时间线行(执行过程折叠块内) */
  compact?: boolean;
}>();

/* 默认折叠(展开看参数/结果);运行中保持头部展示状态 */
const open = ref(false);

const running = computed(() => props.segs.some((s) => s.status === 'running'));
const failed = computed(
  () => props.segs.filter((s) => s.status === 'error' || s.status === 'denied').length
);

/** 工具名:同一工具聚合时显示「名称 ×N」,混合时列出去重后的名称 */
const names = computed(() => {
  const list = props.segs.map((s) => s.label || toolLabel(s.tool));
  if (list.every((n) => n === list[0])) return `${list[0]} ×${list.length}`;
  return Array.from(new Set(list)).join(', ');
});

/** 总耗时(组内所有调用用时之和) */
const durTotal = computed(() =>
  props.segs.reduce((sum, s) => sum + (typeof s.durMs === 'number' ? s.durMs : 0), 0)
);

/** 状态摘要:执行中 / 完成(含耗时、失败计数) */
const summary = computed(() => {
  if (running.value) return '执行中';
  if (failed.value > 0) return `${failed.value} 个失败`;
  if (durTotal.value <= 0) return '完成';
  return `完成 · ${
    durTotal.value < 1000 ? `${durTotal.value} ms` : `${(durTotal.value / 1000).toFixed(1)} s`
  }`;
});

const dotClass = computed(() => (running.value ? 'running' : failed.value > 0 ? 'error' : 'done'));

/* ---------- 单工具详情 ---------- */
function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

function fmtDur(s: ToolSeg): string {
  if (typeof s.durMs !== 'number') return '—';
  return s.durMs < 1000 ? `${s.durMs} ms` : `${(s.durMs / 1000).toFixed(1)} s`;
}

function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

const stateText = (s: ToolSeg): string =>
  s.status === 'running'
    ? '运行中…'
    : s.status === 'done'
      ? `完成 · ${fmtDur(s)}`
      : s.status === 'denied'
        ? '已拒绝'
        : s.status === 'interrupted'
          ? '已中断'
          : '失败';

const itemDotClass = (s: ToolSeg): string =>
  s.status === 'running'
    ? 'running'
    : s.status === 'done'
      ? 'done'
      : s.status === 'denied'
        ? 'denied'
        : 'error';

const showArgs = (s: ToolSeg) => !!s.args && s.args !== '{}';
const showResult = (s: ToolSeg) => !!s.result;
const showFiles = (s: ToolSeg) => !!s.attachments && s.attachments.length > 0;

/** 单行参数摘要:组内各次调用的参数摘要(最多 3 条),让工具行也能看出「在动哪些东西」 */
const previewText = computed(() => {
  const parts = props.segs.map((s) => toolArgsSummary(s.args, 28)).filter(Boolean);
  if (!parts.length) return undefined;
  const text = parts.slice(0, 3).join(' · ');
  return parts.length > 3 ? `${text} …` : text;
});
</script>

<template>
  <StepCard class-name="tool tool-group" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ToolIcon /></template>
    <template #label><code class="tool-name">{{ names }}</code></template>
    <template v-if="previewText" #preview>{{ previewText }}</template>
    <template #meta>
      <span class="dot status-dot" :class="dotClass" />
      {{ summary }}
    </template>
    <!-- 被聚合的中间思考段(紧凑模式跨思考段合并同类工具时收集,展开可见) -->
    <div v-if="thinks && thinks.length" class="tool-group-thinks">
      <div v-for="t in thinks" :key="t.id" class="tool-group-think">
        <div class="mini-label">思考</div>
        <div class="thought-text">{{ t.text }}</div>
      </div>
    </div>
    <div v-for="(s, i) in segs" :key="s.id" class="tool-group-item" :class="{ 'is-last': i === segs.length - 1 }">
      <div class="tool-group-item-head">
        <span class="dot status-dot" :class="itemDotClass(s)" />
        <code class="tool-name">{{ s.label || toolLabel(s.tool) }}</code>
        <span class="tool-group-state">{{ stateText(s) }}</span>
      </div>
      <div v-if="showArgs(s)" class="tool-params">
        <div class="mini-label">参数</div>
        <pre><code>{{ s.args }}</code></pre>
      </div>
      <div v-if="showResult(s)" class="tool-result">
        <div class="mini-label">结果</div>
        <pre class="result-text">{{ s.result }}</pre>
      </div>
      <div v-if="showFiles(s)" class="tool-result">
        <div class="mini-label">附件</div>
        <div class="tool-files">
          <span v-for="a in s.attachments" :key="a.path" class="tool-file" :title="a.path">
            📎 {{ a.name }} ({{ fmtSize(a.size) }})
          </span>
        </div>
      </div>
      <div v-if="!showArgs(s) && !showResult(s) && !showFiles(s)" class="tool-empty">
        {{ s.status === 'running' ? '正在执行…' : '无输入输出' }}
      </div>
    </div>
  </StepCard>
</template>
