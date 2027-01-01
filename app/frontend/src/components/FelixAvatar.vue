<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { InterruptInfo, Seg } from '../types';
import { runningSegment } from '../streamModel';
import idle from '../assets/avatar-laptop.webp';
import think from '../assets/avatar-think.webp';
import typing from '../assets/avatar-type.webp';
import done from '../assets/avatar-done.webp';
import error from '../assets/avatar-err.webp';

const props = defineProps<{ streaming: boolean; segments: Seg[]; interrupt?: InterruptInfo['kind'] }>();
// 只响应当前气泡的收尾事件。切换对话、虚拟列表重新挂载历史消息不重播。
const finished = ref(false);
watch(() => props.streaming, (live, wasLive, onCleanup) => {
  finished.value = wasLive && !live && !props.interrupt;
  if (!finished.value) return;
  const timer = window.setTimeout(() => { finished.value = false; }, 1800);
  onCleanup(() => window.clearTimeout(timer));
});
const face = computed(() => {
  if (!props.streaming) {
    if (props.interrupt === 'error') return error;
    return finished.value && !props.interrupt ? done : idle;
  }
  const active = runningSegment(props.segments);
  return active?.type === 'text' || active?.type === 'tool' ? typing : think;
});
</script>

<template>
  <div class="avatar relative mt-0.5 size-7 shrink-0" :class="{ live: streaming, finished, failed: interrupt === 'error' }">
    <Transition name="expression">
      <img :key="face" :src="face" draggable="false" alt="Felix" class="absolute inset-0 size-full select-none" />
    </Transition>
  </div>
</template>

<style scoped>
.avatar { border-radius: 50%; background: var(--weak-card); }
.avatar img { border-radius: 50%; }
.avatar::after {
  content: '';
  position: absolute;
  inset: -2px;
  border-radius: 50%;
  pointer-events: none;
}
.live::after { border: 1.5px solid var(--status); animation: pulse 2.4s ease-in-out infinite; }
.finished::after { border: 1.5px solid var(--success); }
.failed::after { border: 1.5px solid var(--error); }
.expression-enter-active, .expression-leave-active { transition: opacity .16s, transform .22s var(--ease-out-soft); }
.expression-enter-from { opacity: 0; transform: scale(.9); }
.expression-leave-to { opacity: 0; }
@keyframes pulse { 0%, 100% { opacity: .35; } 50% { opacity: 1; } }
</style>
