<script setup lang="ts">
import { computed } from 'vue';
import type { ProcessState } from '../types';
import { ThinkIcon, ToolIcon } from './icons';

/**
 * 过程状态行:气泡内唯一的执行态指示(取代原先的「执行过程」/「思考过程」折叠块)。
 * 只显示「现在在干嘛」——思考中 / 工具名序列 + 计数 + 时长 / 正文输出呼吸灯 / 完成统计;
 * 详细内容(思考正文、工具参数与结果、中间正文)不在这里渲染。
 */
const props = defineProps<{
  /** 当前动作:等待首个响应 / 思考中 / 工具执行中 / 正文输出中 / 已完成 */
  state: ProcessState;
  /** 工具名序列(调用顺序;运行中的那个带转圈) */
  tools: string[];
  /** 正在执行的工具在 tools 中的下标(-1 = 无) */
  runningIdx: number;
  /** 工具调用总数 */
  toolCalls: number;
  /** 思考段数 */
  rounds: number;
  /** 失败/被拒绝的工具调用数 */
  failed: number;
  /** 已用时长文本(如「58 s」;无则不显示) */
  elapsed?: string;
}>();

/* 工具名过多时只展示最近几个,前面用「…」占位,避免状态行被撑长 */
const MAX_TOOLS = 6;
const shownTools = computed(() => {
  const list = props.tools;
  if (list.length <= MAX_TOOLS) return list.map((name, i) => ({ name, i }));
  const start = list.length - (MAX_TOOLS - 1);
  return [
    { name: '…', i: -1 },
    ...list.slice(start).map((name, k) => ({ name, i: start + k })),
  ];
});

/** 完成态摘要:有工具调用时报次数(顺带失败数),否则报思考段数 */
const doneText = computed(() => {
  if (props.toolCalls > 0) {
    return `${props.toolCalls} 次工具调用${props.failed > 0 ? ` · ${props.failed} 个失败` : ''}`;
  }
  return props.rounds > 1 ? `${props.rounds} 段思考` : '思考';
});

/** 完成态图标:有工具调用用工具图标,纯思考用灯泡 */
const doneIcon = computed(() => (props.toolCalls > 0 ? ToolIcon : ThinkIcon));
</script>

<template>
  <div class="proc-status" :class="state">
    <!-- 等待首个响应(尚无任何段) -->
    <template v-if="state === 'waiting'">
      <span class="wait-dot" />
      <span class="proc-status-text">正在等待回复…</span>
    </template>

    <!-- 思考中 -->
    <template v-else-if="state === 'thinking'">
      <span class="proc-status-icon"><ThinkIcon /></span>
      <span class="proc-status-text">思考中</span>
      <span class="proc-status-meta">
        <span class="proc-spin" />
        <span v-if="elapsed">{{ elapsed }}</span>
      </span>
    </template>

    <!-- 工具循环:工具名序列(执行中的那个带转圈)+ 调用次数 + 已用时长 -->
    <template v-else-if="state === 'tools'">
      <span class="proc-status-icon"><ToolIcon /></span>
      <span class="proc-status-tools">
        <span v-for="t in shownTools" :key="t.i" class="proc-status-tool">
          <code class="tool-name">{{ t.name }}</code>
          <span v-if="t.i === runningIdx" class="proc-spin" />
        </span>
      </span>
      <span class="proc-status-meta">
        {{ toolCalls }} 个工具调用<template v-if="elapsed"> · {{ elapsed }}</template>
      </span>
    </template>

    <!-- 正文输出中:只留一颗呼吸灯(正文本身就在气泡里) -->
    <template v-else-if="state === 'output'">
      <span class="wait-dot" />
    </template>

    <!-- 已完成:一行统计 -->
    <template v-else>
      <span class="proc-status-icon"><component :is="doneIcon" /></span>
      <span class="proc-status-text">{{ doneText }}</span>
      <span v-if="elapsed" class="proc-status-meta">{{ elapsed }}</span>
    </template>
  </div>
</template>
