<script setup lang="ts">
import { computed, inject, type ComputedRef } from 'vue';
import type { Seg } from '../types';

const props = defineProps<{ convId: string; resume?: () => void; segments: Seg[]; streaming: boolean }>();
const controls = inject<{ pause: (id: string) => void; limits: ComputedRef<{ level: 'fast' | 'standard' | 'strict'; rounds: number }>; save: (level: 'fast' | 'standard' | 'strict') => Promise<void> }>('loopControl');
const levels = [
  { value: 'fast', label: '快速（1轮）' },
  { value: 'standard', label: '标准（2轮）' },
  { value: 'strict', label: '严格（5轮）' },
] as const;
async function apply(event: Event) {
  const level = String(new FormData(event.target as HTMLFormElement).get('level')) as 'fast' | 'standard' | 'strict';
  await controls?.save(level);
  props.resume?.();
}
const labels = { PASS: '通过', FAIL: '未满足', BLOCKED: '受阻', UNVERIFIED: '待验证' };
interface Report {
  criteria: string[];
  round: number;
  tokens?: number; limit?: number; released?: boolean;
  expired: number;
  regressed: number[] | null;
  checks: { id: number; status: keyof typeof labels; detail: string; source: string }[] | null;
}
const panel = computed(() => {
  let phase = '';
  for (let i = props.segments.length - 1; i >= 0; i--) {
    const s = props.segments[i];
    if (s.type !== 'tool' || s.tool !== 'loop_verify') continue;
    if (!phase && s.error && !s.loopReport) phase = '验收暂停';
    if (!phase && s.status === 'running') phase = props.streaming ? '验收中' : '已中断';
    if (!s.loopReport) {
      if (!phase || s.callId?.endsWith('-plan')) return null;
      continue;
    }
    try {
      const report: Report = JSON.parse(s.loopReport);
      const passed = report.checks?.filter(c => c.status === 'PASS').length ?? 0;
      const total = report.criteria.length;
      const rows = report.criteria.map((title, i) => ({ title, check: report.checks?.find(c => c.id === i + 1), regression: report.regressed?.includes(i + 1) }));
      phase ||= s.error ? '验收暂停' : report.released ? '已放行' : passed === total ? '全部通过' : !props.streaming ? '未完成' : report.checks ? '修复中' : '执行中';
      return { report, rows, passed, total, phase };
    } catch { return null; }
  }
  return null;
});
</script>

<template>
  <details v-if="panel" class="mt-3 rounded-card border border-border bg-bg text-xs text-text-secondary">
    <summary class="cursor-pointer px-3 py-2">
      <strong class="text-text">Loop · {{ panel.phase }}</strong>
      <span v-if="panel.report.checks"> · 第 {{ panel.report.round }} 轮结果</span>
      · 通过 {{ panel.passed }}/{{ panel.total }} · 待完成 {{ panel.total - panel.passed }}
      <span v-if="panel.report.regressed?.length" class="text-error"> · 回归 {{ panel.report.regressed.length }}</span>
      <div class="mt-2 h-1 overflow-hidden rounded-xs bg-border"><div class="h-full bg-success" :style="{ width: `${100 * panel.passed / panel.total}%` }" /></div>
    </summary>
    <div class="px-3 py-2">验收消耗 {{ panel.report.tokens ?? 0 }} tokens · {{ panel.report.round }} / {{ panel.report.limit ?? '—' }} 轮</div>
    <form v-if="controls && (streaming || resume)" class="flex flex-wrap items-center gap-2 px-3 pb-2" @submit.prevent="apply">
      <button v-if="streaming" type="button" class="rounded-ctrl border border-border px-2 py-1" @click="controls.pause(convId)">暂停</button>
      <label>档位
        <select name="level" class="rounded-xs border border-border" :value="controls.limits.value.level">
          <option v-for="level in levels" :key="level.value" :value="level.value">{{ level.label }}</option>
        </select>
      </label>
      <button class="rounded-ctrl border border-border px-2 py-1">{{ streaming ? '保存全局设置（下次请求生效）' : '保存全局设置并继续' }}</button>
    </form>
    <div v-for="(row, i) in panel.rows" :key="i" class="break-words border-t border-border px-3 py-2 leading-5">
      <span :class="row.check?.status === 'PASS' ? 'text-success' : row.check ? 'text-error' : ''">R{{ i + 1 }} · {{ row.regression ? '回归 · ' : '' }}{{ row.check ? labels[row.check.status] : '待验收' }}</span>
      <span class="ml-2 text-text">{{ row.title }}</span>
      <div v-if="row.check">{{ row.check.detail }} <span v-if="row.check.source">[{{ row.check.source }}]</span></div>
    </div>
    <div v-if="panel.report.expired" class="px-3 pb-2">累计撤销 {{ panel.report.expired }} 条旧证据</div>
  </details>
</template>
