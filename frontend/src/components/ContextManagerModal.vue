<script setup lang="ts">
import { computed, watch } from 'vue';
import type { ChatMessage } from '../types';
import { splitTurns, msgText, isInContext, estimateMsgTokens, fmtTokensShort, type ContextTurn } from '../utils/contextCanvas';
import { CloseIcon } from './icons';

const props = defineProps<{
  open: boolean;
  messages: ChatMessage[];
  onClose: () => void;
  onToggleMsg: (msgId: string, inContext: boolean) => void;
  onSetAll: (inContext: boolean) => void;
}>();

/* 回合切分:user + 其后 AI 为一个画布单元(与后端 splitMessageTurns 口径一致) */
const turns = computed(() => splitTurns(props.messages));

/* 回合 token 估算:user + AI 正文合计 */
const turnTokens = (t: ContextTurn): number =>
  (t.user ? estimateMsgTokens(t.user) : 0) + (t.ai ? estimateMsgTokens(t.ai) : 0);

const carried = computed(() => props.messages.filter(isInContext).length);

/* 回合内 AI 消息的摘要行:正文 + 工具调用次数 */
const aiSummary = computed(() => {
  const map = new Map<string, string>();
  for (const t of turns.value) {
    if (!t.ai) continue;
    const toolCount = (t.ai.segments || []).filter((s) => s.type === 'tool').length;
    const text = msgText(t.ai).replace(/\s+/g, ' ');
    const body = text.length > 120 ? text.slice(0, 120) + '…' : text;
    map.set(t.ai.id, toolCount > 0 ? `${body || '(仅工具调用)'} · 工具调用 ${toolCount} 次` : body);
  }
  return map;
});

/* Esc 关闭(组件由外层 v-if 控制、仅在打开时创建,immediate 确保监听注册) */
watch(
  () => props.open,
  (open) => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') props.onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  },
  { immediate: true }
);
</script>

<template>
  <div v-if="open" class="overlay" @click="onClose">
    <div class="dialog ctx-canvas" @click.stop>
      <div class="dialog-head">
        <span>上下文画布</span>
        <span class="ctx-carried-hint">携带 {{ carried }}/{{ messages.length }} 条</span>
        <button class="icon-btn" aria-label="关闭" @click="onClose">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body ctx-canvas-body">
        <div v-if="turns.length === 0" class="ctx-empty">暂无消息</div>
        <div v-for="t in turns" :key="t.key" class="ctx-turn-card">
          <div class="ctx-turn-head">
            <span class="ctx-turn-title">回合</span>
            <span class="ctx-turn-tokens">≈{{ fmtTokensShort(turnTokens(t)) }} tokens</span>
          </div>
          <!-- 用户消息行 -->
          <label v-if="t.user" class="ctx-msg-row">
            <input
              type="checkbox"
              class="flex-none accent-[var(--status)] cursor-pointer"
              :checked="t.user.inContext !== false"
              @change="onToggleMsg(t.user.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="ctx-role ctx-role-user">你</span>
            <span class="ctx-msg-text">{{ msgText(t.user).replace(/\s+/g, ' ') || '(空)' }}</span>
          </label>
          <!-- AI 回复行 -->
          <label v-if="t.ai" class="ctx-msg-row">
            <input
              type="checkbox"
              class="flex-none accent-[var(--status)] cursor-pointer"
              :checked="t.ai.inContext !== false"
              @change="onToggleMsg(t.ai.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="ctx-role ctx-role-ai">AI</span>
            <span class="ctx-msg-text">{{ aiSummary.get(t.ai.id) || '(空)' }}</span>
          </label>
        </div>
      </div>
      <div class="flex-none flex items-center gap-2 px-4 py-3 border-t border-border">
        <button class="btn-outline" @click="onSetAll(true)">全部携带</button>
        <button class="btn-outline" @click="onSetAll(false)">清空上下文</button>
        <button class="btn-solid ml-auto" @click="onClose">完成</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 近全屏画布弹窗 */
.ctx-canvas {
  width: min(1100px, 94vw);
  height: 86vh;
  max-height: 86vh;
}
.ctx-carried-hint {
  margin-left: auto;
  margin-right: 8px;
  font-size: 12px;
  font-weight: normal;
  color: var(--text-secondary);
}
.ctx-canvas-body {
  overflow-y: auto;
  padding: 16px;
  gap: 12px;
}
.ctx-empty {
  padding: 24px;
  text-align: center;
  font-size: 12px;
  color: var(--text-secondary);
}
.ctx-turn-card {
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--bg);
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.ctx-turn-head {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 11px;
  color: var(--text-secondary);
}
.ctx-turn-tokens {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
}
.ctx-msg-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
  cursor: pointer;
  font-size: 12px;
  padding: 2px 0;
}
.ctx-role {
  flex: none;
  width: 30px;
  text-align: center;
  font-size: 10px;
  line-height: 18px;
  border-radius: 3px;
}
.ctx-role-user {
  color: #fff;
  background: var(--status);
}
.ctx-role-ai {
  color: var(--text-secondary);
  background: var(--default);
  border: 1px solid var(--border);
}
.ctx-msg-text {
  flex: 1;
  min-width: 0;
  color: var(--text);
  line-height: 1.5;
  word-break: break-word;
}
</style>
