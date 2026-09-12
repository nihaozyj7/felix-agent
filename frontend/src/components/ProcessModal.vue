<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue';
import type { ProcessStep } from '../types';
import { CloseIcon } from './icons';
import Portal from './Portal.vue';

/**
 * 过程弹层:点气泡状态行展开的完整过程(思考段 / 工具调用 / 中间正文)。
 * 气泡里只留一行状态,步骤树只在弹层打开时挂载——多次对话后不再累积大量步骤 DOM,
 * 这是气泡渲染压力的主要来源。
 */
const props = defineProps<{
  /** 过程步骤(MessageItem 的 buildStepList 产出;已按紧凑时间线呈现) */
  steps: ProcessStep[];
  /** 头部摘要(如「3 段思考 · 11 次工具调用」) */
  summary: string;
  onClose: () => void;
}>();

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <Portal>
    <div class="overlay" @click="onClose">
      <div
        class="dialog"
        role="dialog"
        aria-label="本次回复的过程"
        style="width: min(720px, 92vw); max-height: 84vh"
        @click.stop
      >
        <div class="dialog-head">
          <span class="flex-none text-[13px] font-semibold">本次回复的过程</span>
          <span v-if="summary" class="hint flex-1 min-w-0 overflow-hidden text-ellipsis whitespace-nowrap">{{ summary }}</span>
          <div v-else class="flex-1"></div>
          <button class="icon-btn" aria-label="关闭" @click="onClose">
            <CloseIcon />
          </button>
        </div>
        <div class="dialog-body">
          <div class="process-modal-body scroll">
            <div class="process-steps">
              <component v-for="st in steps" :key="st.key" :is="st.comp" v-bind="st.props" />
            </div>
          </div>
        </div>
      </div>
    </div>
  </Portal>
</template>
