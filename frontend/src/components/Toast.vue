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
  <div v-if="state" class="toast" :class="{ out: state.leaving }">
    <CheckIcon style="color: var(--success)" />
    <span>{{ state.text }}</span>
  </div>
</template>
