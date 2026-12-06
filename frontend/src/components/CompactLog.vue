/**
 * 压缩过程日志(上下文面板与状态栏浮层共用)。
 *
 * 用户对这块的要求:能看到「模型输出了什么、调用了什么工具、消耗了多少 token」,
 * 而且**新的请求插入到最上边** —— 所以列表倒序渲染:最新一条永远在顶部,
 * 既不用往下翻,也不需要自动滚屏(自动滚屏在长列表里反而会打断阅读)。
 *
 * 数据仍是后端推来的时间正序(CompactRunState.logs),倒序只发生在渲染层。
 */
<script setup lang="ts">
import { computed } from 'vue';
import type { CompactLogLine } from '../types';

const props = defineProps<{
  logs: CompactLogLine[];
  /** 起始时刻(ms):行首的 mm:ss 是相对它算的,与界面上「已用 Ns」同一口径 */
  startedAt: number;
  /** 还没有任何日志时的占位文案 */
  empty?: string;
  /** true = 撑满父容器(flex:1)并在内部滚动(上下文面板);false = 固定最大高度(浮层) */
  fill?: boolean;
}>();

/** 新的在最上边 */
const rows = computed(() => [...props.logs].reverse());

const stamp = (at: number): string => {
  const d = Math.max(0, Math.round((at - props.startedAt) / 1000));
  const m = Math.floor(d / 60);
  const s = d % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
};
</script>

<template>
  <div class="cp-log" :class="{ 'is-fill': fill }" role="log" aria-label="压缩过程日志">
    <div v-if="!rows.length" class="cp-log-line text-text-secondary">
      {{ empty || '等待子 agent 的第一次请求…' }}
    </div>
    <div v-for="(l, i) in rows" :key="`${l.at}-${i}`" class="cp-log-line">
      <span class="cp-log-time num mono">{{ stamp(l.at) }}</span>
      <span class="cp-log-text">{{ l.text }}</span>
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
/* 面板里:占满剩余高度、自己滚动(外层不再套一层滚动区) */
.cp-log.is-fill {
  flex: 1;
  min-height: 0;
  max-height: none;
  margin: 2px 20px 12px;
  padding: 8px 10px;
  border-radius: var(--card-radius);
  gap: 3px;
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
