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
  <div
    v-if="ask"
    class="flex items-start gap-2.5 mx-3.5 mb-1.5 px-3 py-2.5 border rounded-lg bg-bg shadow-[0_6px_20px_rgba(0,0,0,0.25)] animate-[toolask-slide_0.22s_ease]"
    style="border-color: color-mix(in srgb, var(--accent) 45%, var(--border))"
    role="alertdialog"
    aria-label="工具授权请求"
  >
    <div class="flex-1 min-w-0 flex flex-col gap-1">
      <span class="flex items-center gap-1.5 text-[13px] font-semibold text-text">
        <BotIcon class="text-accent" /> 等待授权 · {{ toolLabel(ask.tool) }}
      </span>
      <span class="text-[11.5px] text-text-secondary">已暂停生成,等待你的决定</span>
      <div class="flex flex-col gap-[3px] m-0 px-2 py-1.5 bg-[var(--bg-soft,rgba(128,128,128,0.07))] border border-border rounded-md text-[11.5px] leading-normal max-h-[120px] overflow-auto text-text">
        <div v-for="(r, i) in rows" :key="i" class="flex items-start gap-2">
          <span class="flex-none w-[74px] text-text-secondary whitespace-nowrap overflow-hidden text-ellipsis">{{ r.label }}</span>
          <span class="flex-1 min-w-0 whitespace-pre-wrap break-all text-text">{{ r.value }}</span>
        </div>
      </div>
    </div>
    <div class="flex-none flex flex-col gap-1.5 pt-0.5">
      <button class="btn-outline" @click="onAnswer(ask.callId, false)">拒绝</button>
      <button class="btn-primary" @click="onAnswer(ask.callId, true)">允许一次</button>
    </div>
  </div>
</template>
