<script setup lang="ts">
import { ref, watch } from 'vue';
import { CheckIcon } from './icons';

const props = defineProps<{
  message: string | null;
  /** 第几次弹(宿主每次 toastMsg 递增):同一句文案再弹一次时 message 不变,
   *  单看 message 的 watch 不会触发,所以「又弹了一次」的信号由序号给出 */
  seq: number;
}>();

const state = ref<{ text: string; leaving: boolean } | null>(null);

/** Toast 通知:每来一次新的 toast(序号变化)就滑入,2.2s 后淡出并移除(与原型一致) */
watch(
  () => props.seq,
  () => {
    const msg = props.message;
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
  <!-- pointer-events-none:提示条浮在顶栏右下方,2.6s 内会把「打开文件夹/工作区」那排按钮
       盖住,不放开就不该吃掉点击(它自己没有任何可点内容,纯展示) -->
  <div
    v-if="state"
    class="pointer-events-none fixed top-[52px] right-4 z-[100] bg-bg border border-border rounded-lg shadow-[0_4px_16px_rgba(0,0,0,0.35)] px-3.5 py-2.5 text-[13px] flex items-center gap-2 animate-[toast-in_0.25s_ease]"
    :class="state.leaving ? 'opacity-0 transition-opacity duration-200' : ''"
  >
    <CheckIcon style="color: var(--success)" />
    <span>{{ state.text }}</span>
  </div>
</template>
