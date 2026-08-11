<script setup lang="ts">
import { computed } from 'vue';
import { BotIcon } from './icons';
import { toolLabel, formatToolArgs } from '../utils/toolNames';

export interface ToolAsk {
  callId: string;
  tool: string;
  args: string;
}

const props = defineProps<{
  ask: ToolAsk | null;
  onAnswer: (callId: string, allow: boolean) => void;
}>();

/** 工具授权悬浮条:显示在输入框上方。危险工具(如执行命令)授权时阻塞调用链,
 * 模型暂停等待用户决定(允许一次 / 拒绝)。参数按工具类型可读化展示,不显示原始 JSON。 */
const rows = computed(() => (props.ask ? formatToolArgs(props.ask.tool, props.ask.args) : []));
</script>

<template>
  <div v-if="ask" class="toolask-bar" role="alertdialog" aria-label="工具授权请求">
    <div class="toolask-bar-main">
      <span class="toolask-bar-title">
        <BotIcon /> 等待授权 · {{ toolLabel(ask.tool) }}
      </span>
      <span class="toolask-bar-hint">已暂停生成,等待你的决定</span>
      <div class="toolask-bar-args">
        <div v-for="(r, i) in rows" :key="i" class="toolask-arg-row">
          <span class="toolask-arg-label">{{ r.label }}</span>
          <span class="toolask-arg-value">{{ r.value }}</span>
        </div>
      </div>
    </div>
    <div class="toolask-bar-actions">
      <button class="btn-outline" @click="onAnswer(ask.callId, false)">拒绝</button>
      <button class="btn-primary" @click="onAnswer(ask.callId, true)">允许一次</button>
    </div>
  </div>
</template>
