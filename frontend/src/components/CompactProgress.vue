/**
 * 压缩过程视图(状态栏浮层 + 上下文面板内共用)。
 *
 * 压缩子 agent 逐段读原文 + 反复改产物可能要跑几分钟。用户对这块的要求很明确:
 *   ① 顶上一眼看出「压缩中,请等待」(带转动动画,不能只是一句灰字);
 *   ② 下半部分是**过程日志**:每次模型请求、它干了什么、输出了什么,一行一条,自动滚屏;
 *   ③ 关掉界面不会让它变成黑箱(运行态在 App 层按对话保存,状态栏常驻)。
 *
 * 两处用法:
 *   - 状态栏胶囊点开 → 浮层(useViewportPanel 按按钮矩形钳制,不能写死 absolute right-0);
 *   - 上下文面板「上下文」tab → inline(不要遮罩与定位外壳)。
 */
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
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
  width: 460,
  maxHeight: 520,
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
  if (!r.finished) return { text: `已用 ${seconds.value}s`, cls: 'text-status' };
  if (r.canceled) return { text: `已取消 · ${seconds.value}s`, cls: 'text-text-secondary' };
  if (r.error) return { text: `失败 · ${seconds.value}s`, cls: 'text-error' };
  return { text: `完成 · ${seconds.value}s`, cls: 'text-success' };
});
const canCancel = computed(() => running.value && props.run.source === 'manual' && !!props.onCancel);

/* 过程日志:自动滚到底。用户要求「每次发生请求、干了什么、输出了什么都在下方显示并且自动滚屏」,
 * 所以只要行数变化就跟到底部(用户自己往上翻时不打扰:只在贴底时跟随)。 */
const logEl = ref<HTMLElement | null>(null);
let stick = true;
const onLogScroll = () => {
  const el = logEl.value;
  if (el) stick = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
};
watch(
  () => props.run.logs.length,
  async () => {
    if (!logEl.value) return;
    await nextTick();
    const el = logEl.value;
    if (el && stick) el.scrollTop = el.scrollHeight;
  }
);
watch(
  running,
  async (v) => {
    if (v && logEl.value) {
      await nextTick();
      if (logEl.value) logEl.value.scrollTop = logEl.value.scrollHeight;
    }
  }
);

/** 日志行首的 mm:ss(相对起始时刻,和界面上「已用 Ns」同一个口径) */
const stamp = (at: number): string => {
  const d = Math.max(0, Math.round((at - props.run.startedAt) / 1000));
  const m = Math.floor(d / 60);
  const s = d % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
};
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
    <!-- 标题行:运行中是「压缩中,请等待」+ 转动圈,一眼可见,不是灰字 -->
    <div class="flex items-center gap-2">
      <span
        v-if="running"
        class="flex-none w-3.5 h-3.5 rounded-full border-2 border-border border-t-status animate-spin"
        aria-hidden="true"
      ></span>
      <span v-else class="flex-none text-text-secondary"><CompressIcon /></span>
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

    <div v-if="running" class="text-xs font-medium text-status">压缩中,请等待…</div>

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

    <!-- 当前阶段一句话(与下面的过程日志互补:这里是「现在」,日志是「刚刚发生了什么」) -->
    <div class="text-[11px] leading-5 text-text break-words">{{ run.text || '正在准备压缩…' }}</div>

    <!-- 过程日志:每次请求 / 工具调用 / 输出一行,自动滚到底 -->
    <div class="flex flex-col gap-1">
      <div class="flex items-center gap-2 text-[11px] text-text-secondary">
        <span>压缩过程</span>
        <div class="flex-1"></div>
        <span class="num mono">{{ run.logs.length }} 行</span>
      </div>
      <div
        ref="logEl"
        class="cp-log"
        role="log"
        aria-label="压缩过程日志"
        @scroll="onLogScroll"
      >
        <div v-if="!run.logs.length" class="cp-log-line text-text-secondary">等待子 agent 的第一次请求…</div>
        <div v-for="(l, i) in run.logs" :key="i" class="cp-log-line">
          <span class="cp-log-time num mono">{{ stamp(l.at) }}</span>
          <span class="cp-log-text">{{ l.text }}</span>
        </div>
      </div>
    </div>

    <!-- 终态结果:清理条数 / 覆盖历史 / 摘要字数 -->
    <div v-if="!running && (run.removed > 0 || run.coveredCount > 0)" class="text-[11px] leading-5 text-text-secondary">
      <span>清理 {{ run.removed }} 条旧消息</span>
      <span v-if="run.coveredCount > 0"> · 覆盖 {{ run.coveredCount }} 条历史</span>
      <span v-if="run.summary"> · 摘要 {{ run.summary.length }} 字</span>
    </div>

    <div class="flex items-center gap-2">
      <span v-if="running" class="text-[11px] text-text-secondary">
        期间网关持续有请求是正常的,随时可以停止
      </span>
      <span v-else-if="run.source === 'auto'" class="text-[11px] text-text-secondary">自动压缩由引擎触发,结果已写回历史</span>
      <div class="flex-1"></div>
      <button v-if="canCancel" class="btn-outline text-[11px] px-2 py-1" @click="onCancel">停止压缩</button>
    </div>
  </div>
</template>

<style scoped>
.cp-log {
  max-height: 200px;
  overflow-y: auto;
  padding: 6px 8px;
  border-radius: var(--ctrl-radius);
  background: var(--default);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cp-log-line {
  font-size: 11px;
  line-height: 16px;
  display: flex;
  gap: 6px;
  word-break: break-word;
}
.cp-log-time {
  flex: none;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}
.cp-log-text {
  flex: 1;
  min-width: 0;
  white-space: pre-wrap;
}
</style>
