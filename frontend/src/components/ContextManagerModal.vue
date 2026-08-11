<script setup lang="ts">
import { watch } from 'vue';
import type { ChatMessage } from '../types';
import { segmentsToText } from '../streamModel';
import { CloseIcon } from './icons';

const props = defineProps<{
  open: boolean;
  messages: ChatMessage[];
  onClose: () => void;
  onToggleMsg: (msgId: string, inContext: boolean) => void;
  onSetAll: (inContext: boolean) => void;
}>();

function preview(m: ChatMessage): string {
  const raw = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
  const oneLine = raw.replace(/\s+/g, ' ');
  return oneLine.length > 60 ? oneLine.slice(0, 60) + '…' : oneLine;
}

const carried = () => props.messages.filter((m) => m.inContext !== false).length;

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
    <div class="dialog ctx-dialog" @click.stop>
      <div class="dialog-head">
        <span>上下文管理</span>
        <button class="icon-btn" aria-label="关闭" @click="onClose">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="set-hint">
          勾选的消息将随下一次发送携带给模型;未勾选的不参与上下文。当前携带 {{ carried() }}/{{ messages.length }} 条。
        </div>
        <div class="ctx-list scroll">
          <div v-if="messages.length === 0" class="candidate-empty">暂无消息</div>
          <label v-for="m in messages" :key="m.id" class="ctx-item">
            <input
              type="checkbox"
              :checked="m.inContext !== false"
              @change="onToggleMsg(m.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="ctx-role" :class="m.role === 'user' ? 'me' : 'ai'">{{ m.role === 'user' ? '你' : 'AI' }}</span>
            <span class="ctx-text">{{ preview(m) || '(空)' }}</span>
          </label>
        </div>
      </div>
      <div class="dialog-foot">
        <button class="btn-outline" @click="onSetAll(true)">全部携带</button>
        <button class="btn-outline" @click="onSetAll(false)">清空上下文</button>
        <button class="btn-solid" @click="onClose">完成</button>
      </div>
    </div>
  </div>
</template>
