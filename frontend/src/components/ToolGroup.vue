<script setup lang="ts">
import { ref, computed } from 'vue';
import type { Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

const props = defineProps<{ segs: ToolSeg[]; /** 紧凑时间线行(执行过程折叠块内) */ compact?: boolean }>();

/* 默认折叠(展开看参数/结果);运行中保持头部展示状态 */
const open = ref(false);

const total = computed(() => props.segs.length);
const running = computed(() => props.segs.some((s) => s.status === 'running'));
const failed = computed(
  () => props.segs.filter((s) => s.status === 'error' || s.status === 'denied').length
);

/** 工具名列表(同回合并行调用) */
const names = computed(() => props.segs.map((s) => s.label || toolLabel(s.tool)).join(', '));

/** 状态摘要:执行中 / 完成(含失败计数) */
const summary = computed(() => {
  if (running.value) return `${total.value} 个工具调用 · 执行中`;
  return `${total.value} 个工具调用${failed.value > 0 ? `,${failed.value} 个失败` : ''}`;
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
</script>

<template>
  <StepCard class-name="tool tool-group" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ToolIcon /></template>
    <template #label><code class="tool-name">{{ names }}</code></template>
    <template #meta>
      <span class="dot status-dot" :class="dotClass" />
      {{ summary }}
    </template>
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
