<script setup lang="ts">
import { computed, ref, watch, watchEffect } from 'vue';
import type { Seg } from '../types';
import { canonicalTool, toolLabel } from '../utils/toolNames';
import { toolActivity } from '../utils/toolActivity';
import { toolDuration } from '../utils/duration';
import { FileIcon, EditIcon, ImageIcon, SearchIcon, FolderIcon, CodeIcon, ClockIcon, ToolIcon, StepChevronIcon } from './icons';
import ToolStep from './ToolStep.vue';

type Tool = Extract<Seg, { type: 'tool' }>;
const props = defineProps<{ tools: Tool[]; batch: Tool[]; streaming: boolean; historyEntry: boolean }>();
const emit = defineEmits<{ history: [] }>();
const historyTitle = computed(() => `查看全部 ${props.tools.length} 次调用记录`);
const icons: Record<string, typeof ToolIcon> = {
  read: FileIcon, edit: EditIcon, write: EditIcon, view_image: ImageIcon, ocr: ImageIcon,
  grep: SearchIcon, glob: SearchIcon, ls: FolderIcon, run_command: CodeIcon,
  agent_wait: ClockIcon, background: ClockIcon, mcp__deepseek__search: SearchIcon,
};

// 只保留主动展开的旧调用，直到用户关闭或该段被回滚。
const selected = ref<string>();
const pinned = computed(() => selected.value ? props.tools.find(s => s.id === selected.value) : undefined);
watch(pinned, s => { if (!s) selected.value = undefined; });
const visible = computed(() => {
  const list = props.streaming || props.batch.some(s => ['interrupted', 'error', 'denied'].includes(s.status))
    ? props.batch : [];
  const keep = pinned.value;
  return keep && !list.includes(keep) ? [keep, ...list] : list;
});
const rows = computed(() => visible.value.map(s => ({
  s, icon: icons[canonicalTool(s.tool)] || ToolIcon,
  ...toolActivity(s, s.label || toolLabel(s.tool)),
})));

const now = ref(Date.now());
watchEffect(clean => {
  if (!visible.value.some(s => s.status === 'running')) return;
  now.value = Date.now();
  const timer = window.setInterval(() => now.value = Date.now(), 1000);
  clean(() => clearInterval(timer));
});
function duration(s: Tool, pending: boolean) {
  const running = s.status === 'running';
  const ms = running && s.ts ? now.value - s.ts : s.durMs;
  // 接收参数期间不重复提示「执行中」，超过一秒仍显示计时。
  return pending && (!ms || ms < 1000) ? '' : toolDuration(ms, running);
}
</script>

<template>
  <TransitionGroup v-if="rows.length" tag="div" name="batch" class="min-w-0 text-text-secondary text-xs">
    <div v-for="(r, i) in rows" :key="r.s.id" class="live-row" :class="{ branch: i < rows.length - 1 }">
      <div class="min-w-0 min-h-0 pl-5">
        <button v-if="i === 0 && historyEntry" type="button" class="history-entry absolute left-0 top-0 w-5 h-7 flex items-center justify-center cursor-pointer rounded-xs hover:bg-hover-overlay hover:text-text"
          :title="historyTitle" :aria-label="historyTitle" aria-expanded="false" @click="emit('history')">
          <StepChevronIcon class="size-3.5 -rotate-90" />
        </button>
        <button type="button"
          class="live-action flex w-fit max-w-full h-7 items-center gap-2 pl-1 pr-2 rounded-ctrl hover:bg-hover-overlay cursor-pointer tabular-nums text-left whitespace-nowrap"
          :class="{ running: r.s.status === 'running' }" :aria-expanded="selected === r.s.id"
          :title="r.hint" @click="selected = selected === r.s.id ? undefined : r.s.id">
          <component :is="r.icon" class="size-3.5 shrink-0 stroke-[3.09]" />
          <span class="flex items-center min-w-0 gap-2 overflow-hidden text-[13px]" :class="{ 'tool-highlight': r.s.status === 'running' }">
            <span class="shrink-0 truncate max-w-[min(9em,100%)]" :title="r.label">{{ r.name }}</span>
            <span v-if="r.target" class="live-target truncate max-w-[20em]" dir="auto">{{ r.target }}</span>
            <span v-else-if="r.pending" class="truncate">接收参数…</span>
          </span>
          <span v-if="r.status" class="text-error shrink-0">{{ r.status }}</span>
          <span v-else-if="r.diff" class="shrink-0" title="本次编辑新增和删除的行数">
            <span class="text-success">+{{ r.diff.added }}</span> <span class="text-error">−{{ r.diff.removed }}</span>
          </span>
          <span v-else-if="r.meta" class="shrink-0 truncate max-w-[32%]" :title="r.meta">{{ r.meta }}</span>
          <span class="live-time shrink-0 empty:hidden">{{ duration(r.s, r.pending) }}</span>
        </button>
        <ToolStep v-if="selected === r.s.id" :seg="r.s" compact headless />
      </div>
    </div>
  </TransitionGroup>
</template>

<style scoped>
.live-action:not(.running) .live-target { color: var(--text); }
.live-action.running { color: var(--status); }
.live-time { font-size: 11px; }
.live-action:not(.running) .live-time { color: color-mix(in srgb, var(--text-secondary) 85%, transparent); }
.live-time::before { content: '·'; margin-right: 8px; }
/* 新旧行同时伸缩，整体高度随两批行数之差连续变化。已打开的行复用原节点。 */
.live-row { position: relative; display: grid; grid-template-rows: 1fr; }
/* 拐角对准 28px 工具行中心。展开单项详情时仅延长竖线，末项在图标处收笔。 */
.live-row::before, .live-row.branch::after {
  content: '';
  position: absolute;
  pointer-events: none;
  left: 10px;
  top: 0;
  border-left: 1px solid var(--border);
}
.live-row::before {
  width: 10px;
  height: 14px;
  border-bottom: 1px solid var(--border);
  border-bottom-left-radius: var(--xs-radius);
}
.live-row.branch::after { top: 10px; bottom: 0; }
.history-entry svg { opacity: 0; }
.history-entry:is(:hover, :focus-visible) svg { opacity: 1; }
.live-row:has(.history-entry:is(:hover, :focus-visible))::before { visibility: hidden; }
.live-row:has(.history-entry:is(:hover, :focus-visible))::after { top: 24px; }
.batch-enter-active, .batch-leave-active {
  overflow: clip;
  transition: grid-template-rows 200ms var(--ease-out-soft), opacity 160ms ease;
}
.batch-leave-active { pointer-events: none; }
.batch-enter-from, .batch-leave-to { grid-template-rows: 0fr; opacity: 0; }
</style>
