<script setup lang="ts">
import { computed, ref, watch, watchEffect } from 'vue';
import type { Seg } from '../types';
import { canonicalTool, toolLabel } from '../utils/toolNames';
import { toolActivity } from '../utils/toolActivity';
import { toolDuration } from '../utils/duration';
import { FileIcon, EditIcon, ImageIcon, SearchIcon, FolderIcon, CodeIcon, ClockIcon, ToolIcon } from './icons';
import ToolStep from './ToolStep.vue';

type Tool = Extract<Seg, { type: 'tool' }>;
const props = defineProps<{ tools: Tool[]; batch: Tool[]; streaming: boolean }>();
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
function duration(s: Tool) {
  const running = s.status === 'running';
  return toolDuration(running && s.ts ? now.value - s.ts : s.durMs, running);
}
</script>

<template>
  <TransitionGroup v-if="rows.length" tag="div" name="batch" class="min-w-0 text-text-secondary text-xs">
    <div v-for="r in rows" :key="r.s.id" class="live-row">
      <div class="min-w-0 min-h-0">
        <button type="button"
          class="live-action relative flex w-fit max-w-full h-8 items-center gap-2.5 pl-[25px] pr-2 rounded-ctrl hover:bg-hover-overlay cursor-pointer tabular-nums text-left whitespace-nowrap"
          :class="{ running: r.s.status === 'running' }" :aria-expanded="selected === r.s.id"
          :title="r.hint" @click="selected = selected === r.s.id ? undefined : r.s.id">
          <component :is="r.icon" class="size-[15px] shrink-0" />
          <span class="shrink-0 truncate max-w-[min(9em,23%)] text-[13px]" :title="r.label">{{ r.name }}</span>
          <span v-if="r.target" class="truncate max-w-[20em] text-text text-sm" dir="auto">{{ r.target }}</span>
          <span v-else-if="r.pending" class="w-16 h-2 rounded-xs bg-active-bg" aria-label="正在接收参数" />
          <span v-if="r.status" class="text-error shrink-0">{{ r.status }}</span>
          <span v-else-if="r.diff" class="shrink-0" title="本次编辑新增和删除的行数">
            <span class="text-success">+{{ r.diff.added }}</span> <span class="text-error">−{{ r.diff.removed }}</span>
          </span>
          <span v-else-if="r.meta" class="shrink-0 truncate max-w-[32%]" :title="r.meta">{{ r.meta }}</span>
          <span v-if="r.s.status === 'running' || r.s.durMs != null" class="shrink-0" :class="{ 'text-text-secondary/80': r.s.status !== 'running' }">{{ duration(r.s) }}</span>
        </button>
        <ToolStep v-if="selected === r.s.id" :seg="r.s" compact headless />
      </div>
    </div>
  </TransitionGroup>
</template>

<style scoped>
.live-action.running {
  color: var(--status);
  background-image: linear-gradient(90deg, var(--active-bg), transparent);
}
.live-action.running::before {
  content: '';
  position: absolute;
  left: 10px;
  width: 2px;
  height: 17px;
  border-radius: var(--xs-radius);
  background: currentColor;
}
/* 新旧行同时伸缩，整体高度随两批行数之差连续变化。已打开的行复用原节点。 */
.live-row { display: grid; grid-template-rows: 1fr; }
.batch-enter-active, .batch-leave-active {
  overflow: clip;
  transition: grid-template-rows 200ms var(--ease-out-soft), opacity 160ms ease;
}
.batch-leave-active { pointer-events: none; }
.batch-enter-from, .batch-leave-to { grid-template-rows: 0fr; opacity: 0; }
</style>
