<script setup lang="ts">
import { ref, watch } from 'vue';
import { CheckIcon } from './icons';

const props = defineProps<{
  message: string | null;
}>();

const state = ref<{ text: string; leaving: boolean } | null>(null);

/** Toast 通知:message 变化时滑入,2.2s 后淡出并移除(与原型一致) */
watch(
  () => props.message,
  (msg) => {
    if (!msg) return;
    state.value = { text: msg, leaving: false };
    const t1 = window.setTimeout(() => {
      if (state.value) state.value = { ...state.value, leaving: true };
    }, 2200);
    const t2 = window.setTimeout(() => {
      state.value = null;
    }, 2600);
    /* watch 回调的清理函数:下次触发或组件卸载时清除定时器 */
    return () => {
      window.clearTimeout(t1);
      window.clearTimeout(t2);
    };
  }
);
</script>

<template>
  <div
    v-if="state"
    class="fixed top-[52px] right-4 z-[100] bg-bg border border-border rounded-lg shadow-[0_4px_16px_rgba(0,0,0,0.35)] px-3.5 py-2.5 text-[13px] flex items-center gap-2 animate-[toast-in_0.25s_ease]"
    :class="state.leaving ? 'opacity-0 transition-opacity duration-200' : ''"
  >
    <CheckIcon style="color: var(--success)" />
    <span>{{ state.text }}</span>
  </div>
</template>
