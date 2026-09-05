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

/** 工具授权卡片:显示在输入框上方。危险工具(如执行命令)授权时阻塞调用链,
 * 模型暂停等待用户决定(允许一次 / 拒绝)。参数按工具类型可读化展示,不显示原始 JSON。 */
const rows = computed(() => (props.ask ? formatToolArgs(props.ask.tool, props.ask.args) : []));
</script>

<template>
  <div
    v-if="ask"
    class="ask-card"
    role="alertdialog"
    aria-label="工具授权请求"
  >
    <!-- 头部:图标徽标 + 标题 + 工具名胶囊 + 等待状态 -->
    <div class="flex items-center gap-2.5">
      <span class="ask-badge"><BotIcon /></span>
      <div class="flex-1 min-w-0 flex flex-col gap-0.5">
        <span class="flex items-center gap-2 text-[13px] font-semibold text-text">
          等待授权
          <span class="ask-tool-chip">{{ toolLabel(ask.tool) }}</span>
        </span>
        <span class="flex items-center gap-1.5 text-[11.5px] text-text-secondary">
          <span class="ask-wait-dot" />已暂停生成,等待你的决定
        </span>
      </div>
    </div>
    <!-- 参数明细 -->
    <div v-if="rows.length" class="ask-args">
      <div v-for="(r, i) in rows" :key="i" class="flex items-start gap-2.5 leading-relaxed">
        <span class="flex-none w-[74px] pt-px text-[11px] text-text-secondary whitespace-nowrap overflow-hidden text-ellipsis">{{ r.label }}</span>
        <span class="flex-1 min-w-0 whitespace-pre-wrap break-all text-[11.5px] text-text">{{ r.value }}</span>
      </div>
    </div>
    <!-- 操作行:拒绝靠左提示、允许靠右 -->
    <div class="flex items-center justify-between gap-2">
      <span class="text-[11px] text-text-secondary">允许后本次调用继续执行</span>
      <div class="flex items-center gap-2">
        <button class="btn-outline" @click="onAnswer(ask.callId, false)">拒绝</button>
        <button class="btn-primary" @click="onAnswer(ask.callId, true)">允许一次</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 授权卡片:左侧强调竖条 + 柔和强调色渐变背景,与气泡区视觉区隔 */
.ask-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0 14px 6px;
  padding: 10px 12px;
  border: 1px solid color-mix(in srgb, var(--accent) 40%, var(--border));
  border-left: 3px solid var(--accent);
  border-radius: 10px;
  background: linear-gradient(
    to right,
    color-mix(in srgb, var(--accent) 8%, var(--bg)),
    var(--bg) 55%
  );
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.18);
  animation: ask-slide 0.22s ease;
}
/* 图标徽标:强调色底 + 圆角方块 */
.ask-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 8px;
  color: var(--text);
  background: color-mix(in srgb, var(--accent) 18%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
}
/* 工具名胶囊 */
.ask-tool-chip {
  padding: 1px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 500;
  color: var(--text);
  background: color-mix(in srgb, var(--accent) 16%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
}
/* 等待呼吸点:与流式光标同源动画 */
.ask-wait-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--warning);
  animation: ask-breathe 1.2s ease-in-out infinite;
}
/* 参数明细块 */
.ask-args {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: 7px;
  background: var(--weak-card);
  max-height: 120px;
  overflow: auto;
}
@keyframes ask-slide {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
@keyframes ask-breathe {
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.55);
  }
}
</style>
