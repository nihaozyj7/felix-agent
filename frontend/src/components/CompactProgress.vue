/**
 * 压缩过程视图(状态栏浮层 + 上下文面板内共用)。
 *
 * 压缩子 agent 逐段读原文可能要跑几分钟;之前界面完全静止,用户无从判断是卡死还是正常。
 * 运行态由 App 层维护(CompactRunState,按对话),本组件只负责展示:
 * 阶段、段进度条、「最近在做的事」、已用秒数,以及运行中的「停止压缩」。
 *
 * 两处用法:
 *   - 状态栏胶囊点开 → 浮层(useViewportPanel 按按钮矩形钳制,不能写死 absolute right-0);
 *   - 上下文面板「上下文」tab → inline(不要遮罩与定位外壳)。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { CompactRunState } from '../types';
import { useViewportPanel } from '../composables/useViewportPanel';
import { CompressIcon } from './icons';

const props = defineProps<{
  run: CompactRunState;
  /** true = 嵌在面板里的卡片(无遮罩、无定位外壳) */
  inline?: boolean;
  /** 浮层的定位基准(状态栏胶囊按钮) */
  anchor?: HTMLElement | null;
  onCancel?: () => void;
  onClose?: () => void;
}>();

const { style: panelStyle } = useViewportPanel({
  anchor: computed(() => props.anchor),
  width: 420,
  maxHeight: 420,
  direction: 'up',
});

/* 已用秒数每秒刷新:运行态本身来自事件,秒数只能自己数 */
const nowMs = ref(Date.now());
let timer: number | null = null;
onMounted(() => {
  timer = window.setInterval(() => (nowMs.value = Date.now()), 1000);
});
onBeforeUnmount(() => {
  if (timer !== null) window.clearInterval(timer);
});

const running = computed(() => !props.run.finished);
const seconds = computed(() => {
  const r = props.run;
  const end = r.finished ? r.startedAt + (r.durationMs || 0) : nowMs.value;
  return Math.max(0, Math.round((end - r.startedAt) / 1000));
});
const pct = computed(() =>
  props.run.total > 0 ? Math.min(100, Math.round((props.run.done / props.run.total) * 100)) : 0
);
const PHASE_LABELS: Record<string, string> = {
  prepare: '准备',
  round: '整理中',
  read: '读取原文',
  chapter: '校验产物',
  finish: '完成',
};
const phaseLabel = computed(() => PHASE_LABELS[props.run.phase] || '进行中');
const title = computed(() => (props.run.source === 'auto' ? '自动压缩上下文' : '手动压缩上下文'));
const stateBadge = computed(() => {
  const r = props.run;
  if (!r.finished) return { text: `压缩中 · ${seconds.value}s`, cls: 'text-status' };
  if (r.canceled) return { text: `已取消 · ${seconds.value}s`, cls: 'text-text-secondary' };
  if (r.error) return { text: `失败 · ${seconds.value}s`, cls: 'text-error' };
  return { text: `完成 · ${seconds.value}s`, cls: 'text-success' };
});
const canCancel = computed(() => running.value && props.run.source === 'manual' && !!props.onCancel);
</script>

<template>
  <div v-if="!inline" class="fixed inset-0 z-30" v-dismiss="onClose" />
  <div
    :class="
      inline
        ? 'flex flex-col gap-2 rounded-card border border-border p-3'
        : 'fixed z-40 flex flex-col gap-2 bg-bg border border-border rounded-card shadow-[0_8px_28px_rgba(0,0,0,0.4)] p-3'
    "
    :style="inline ? undefined : panelStyle"
    :role="inline ? undefined : 'dialog'"
    :aria-label="inline ? undefined : '压缩进度'"
  >
    <div class="flex items-center gap-2">
      <span class="flex-none text-text-secondary"><CompressIcon /></span>
      <span class="text-xs font-semibold">{{ title }}</span>
      <span class="text-[11px] tabular-nums" :class="stateBadge.cls">{{ stateBadge.text }}</span>
      <div class="flex-1"></div>
      <span v-if="!running" class="text-[11px] text-text-secondary">{{ phaseLabel }}</span>
      <button
        v-if="!inline"
        class="w-6 h-6 rounded-ctrl flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="关闭"
        aria-label="关闭压缩进度"
        @click="onClose"
      >
        ✕
      </button>
    </div>

    <!-- 段进度:子 agent 逐段读原文,total 已知时才有分母 -->
    <div v-if="run.total > 0" class="flex items-center gap-2">
      <span class="relative flex-1 h-1.5 rounded-full bg-progress-track overflow-hidden">
        <span
          class="absolute left-0 top-0 bottom-0 rounded-full bg-status transition-[width] duration-300"
          :style="{ width: `${running ? Math.max(3, pct) : 100}%` }"
        />
      </span>
      <span class="num mono text-[11px] text-text-secondary flex-none">{{ run.done }}/{{ run.total }} 段</span>
    </div>

    <!-- 最近在做的事:一行一句,运行中随事件更新 -->
    <div class="text-[11px] leading-5 text-text break-words">{{ run.text || '正在准备压缩…' }}</div>

    <!-- 终态结果:清理条数 / 覆盖历史 / 摘要字数 -->
    <div v-if="!running && (run.removed > 0 || run.coveredCount > 0)" class="text-[11px] leading-5 text-text-secondary">
      <span>清理 {{ run.removed }} 条旧消息</span>
      <span v-if="run.coveredCount > 0"> · 覆盖 {{ run.coveredCount }} 条历史</span>
      <span v-if="run.summary"> · 摘要 {{ run.summary.length }} 字</span>
    </div>

    <div class="flex items-center gap-2">
      <span v-if="running" class="text-[11px] text-text-secondary">
        压缩子 agent 正在逐段读取并整理,期间网关仍在请求属正常
      </span>
      <span v-else-if="run.source === 'auto'" class="text-[11px] text-text-secondary">自动压缩由引擎触发,结果已写回历史</span>
      <div class="flex-1"></div>
      <button v-if="canCancel" class="btn-outline text-[11px] px-2 py-1" @click="onCancel">停止压缩</button>
    </div>
  </div>
</template>
