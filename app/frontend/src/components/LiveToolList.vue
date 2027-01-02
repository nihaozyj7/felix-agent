<script setup lang="ts">
import { computed, ref, watch, watchEffect } from 'vue';
import type { Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { toolArgsSummary } from '../utils/toolArgs';
import { formatDuration } from '../utils/duration';
import { FileIcon, EditIcon, EyeIcon, SearchIcon, FolderIcon, CodeIcon, ClockIcon, ToolIcon } from './icons';
import ToolStep from './ToolStep.vue';

type Tool = Extract<Seg, { type: 'tool' }>;
const props = defineProps<{ tools: Tool[]; streaming: boolean }>();
// 只认已经出现的工具段，下一请求的思考、等待都不清空上一批结果。
const batch = computed(() => {
  const a = props.tools;
  let i = a.length - 1;
  while (i > 0 && (a[i-1].round ?? 0) === (a[i].round ?? 0)) i--;
  return a.slice(i);
});
const selected = ref<string>();
const pinned = computed(() => props.tools.find(s => s.id === selected.value));
watch(pinned, s => { if (!s) selected.value = undefined; });
const visible = computed(() => {
  const list = props.streaming || batch.value.some(s => ['interrupted','error','denied'].includes(s.status)) ? batch.value : [];
  const keep = pinned.value;
  return keep && !list.includes(keep) ? [keep, ...list] : list;
});
const now = ref(Date.now());
watchEffect(clean => {
  if (!visible.value.some(s => s.status === 'running')) return;
  now.value = Date.now();
  const timer = window.setInterval(() => now.value = Date.now(), 1000);
  clean(() => clearInterval(timer));
});
function duration(s: Tool) {
  if (s.status === 'running') return s.ts ? `${Math.max(0, Math.floor((now.value-s.ts)/1000))}s` : '执行中';
  const ms = s.durMs;
  return ms == null ? '' : ms < 1000 ? `${ms}ms` : ms < 60000 ? `${(ms/1000).toFixed(1)}s` : formatDuration(ms);
}
const icons: Record<string, typeof ToolIcon> = { read: FileIcon, edit: EditIcon, write: EditIcon, view_image: EyeIcon, grep: SearchIcon, ls: FolderIcon, pwsh: CodeIcon, agent_wait: ClockIcon, background: ClockIcon };
const lines = (v: string) => v ? v.replace(/\n$/, '').split('\n').length : 0;
function describe(s: Tool) {
  let target = '', hint = '', meta = '', plus = 0, minus = 0;
  try {
    const a = JSON.parse(s.args || '{}') ?? {};
    const file = ['read','edit','write','view_image','ocr'].includes(s.tool);
    const main = file ? a.path : a.command ?? a.pattern ?? a.query ?? a.url ?? a.agent ?? a.task_id ?? a.skill ?? a.path;
    hint = typeof main === 'string' ? main : file ? '' : toolArgsSummary(s.args, 120);
    target = file ? hint.split(/[\\/]/).pop() || hint : hint;
    if (s.tool === 'read' && (a.start_line || a.end_line)) meta = `${a.start_line || 1}–${a.end_line || '末尾'} 行`;
    if (s.status === 'done') {
      const result = s.result || '';
      if (s.tool === 'edit') {
        const edits = a.edits ?? [a];
        const count = result.match(/已替换 (\d+) 处/);
        if (Array.isArray(edits) && edits.every(e => typeof e?.old === 'string' && typeof e.new === 'string' && !e.replace_all)) {
          for (const e of edits) { plus += lines(e.new); minus += lines(e.old); }
        } else if (count) meta = `${count[1]} 处替换`;
      } else if (s.tool === 'write' && typeof a.content === 'string') meta = `写入 ${lines(a.content)} 行`;
      else if (s.tool === 'grep') meta = result.match(/\d+ (?:处匹配|条匹配|个匹配|条命中)/)?.[0] || '';
      else if (s.tool === 'read' && !meta && result && !s.resultPath) meta = `返回 ${lines(result)} 行`;
    }
  } catch { /* 流式参数尚未完整 */ }
  const status = s.status === 'error' ? '失败' : s.status === 'denied' ? '已拒绝' : s.status === 'interrupted' ? '已中断' : '';
  return { s, icon: icons[s.tool] || ToolIcon, name: s.label || toolLabel(s.tool), target, hint, meta, plus, minus, status };
}
const rows = computed(() => visible.value.map(describe));
</script>

<template>
  <div v-if="rows.length" class="ml-2.5 border-l border-border pl-2 min-w-0 text-text-secondary text-xs">
    <div v-for="r in rows" :key="r.s.id" class="live-row">
      <button class="flex w-full h-7 items-center gap-2 px-1.5 rounded-ctrl hover:bg-hover-overlay cursor-pointer tabular-nums text-left"
        :aria-expanded="selected === r.s.id" :title="r.hint" @click="selected = selected === r.s.id ? undefined : r.s.id">
        <svg v-if="r.s.status === 'running'" class="w-3.5 h-3.5 shrink-0 animate-spin" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="2" stroke-dasharray="27 11" /></svg>
        <component v-else :is="r.icon" class="w-3.5 h-3.5 shrink-0" />
        <span class="truncate max-w-1/3 min-w-12">{{ r.name }}</span>
        <span class="truncate flex-1 text-text text-[13px]">{{ r.target }}</span>
        <span v-if="r.status" class="text-error shrink-0">{{ r.status }}</span>
        <span v-else-if="r.plus || r.minus" class="shrink-0" title="替换片段行数（包括上下文，非 Git 净变更）">
          <span class="text-success">+{{ r.plus }}</span> <span class="text-error">−{{ r.minus }}</span>
        </span>
        <span v-else class="truncate max-w-1/3">{{ r.meta }}</span>
        <span class="min-w-12 shrink-0 text-right opacity-75">{{ duration(r.s) }}</span>
      </button>
      <ToolStep v-if="selected === r.s.id" :seg="r.s" compact headless />
    </div>
  </div>
</template>

<style scoped>
@media (prefers-reduced-motion: no-preference) {
  .live-row { animation: reveal 150ms ease-out; }
  @keyframes reveal { from { opacity: 0; } }
}
</style>
