<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useMascot } from '../composables/useMascot';
import LogoMark from './LogoMark.vue';
import ask from '../assets/felix-ask.webp';
import search from '../assets/felix-search.webp';
import notes from '../assets/felix-notes.webp';
import pack from '../assets/felix-pack.webp';
import type { InterruptInfo, Seg } from '../types';
import { COMPACT_TOOL, runningSegment } from '../streamModel';
import idle from '../assets/avatar-laptop.webp';
import think from '../assets/avatar-think.webp';
import typing from '../assets/avatar-type.webp';
import done from '../assets/avatar-done.webp';
import error from '../assets/avatar-err.webp';

const props = defineProps<{ streaming: boolean; waiting: boolean; segments: Seg[]; interrupt?: InterruptInfo['kind'] }>();
const { visible, animated } = useMascot();
// 只响应当前气泡的收尾事件。切换对话、虚拟列表重新挂载历史消息不重播。
const finished = ref(false);
watch(() => props.streaming, (live, wasLive, onCleanup) => {
  finished.value = animated.value && wasLive && !live && !props.interrupt;
  if (!finished.value) return;
  const timer = window.setTimeout(() => { finished.value = false; }, 1800);
  onCleanup(() => window.clearTimeout(timer));
});
const face = computed(() => {
  if (!animated.value) return idle;
  if (!props.streaming) {
    if (props.interrupt === 'error') return error;
    return finished.value && !props.interrupt ? done : idle;
  }
  if (props.waiting) return ask;
  const active = runningSegment(props.segments);
  if (active?.type !== 'tool') return active?.type === 'text' ? typing : think;
  switch (active.tool) {
    case COMPACT_TOOL: return pack;
    case 'grep': case 'ls': case 'view_image': case 'ocr': case 'web_fetch': case 'mcp__deepseek__search': return search;
    case 'read': case 'memory': case 'plan': case 'use_skill': return notes;
    default: return typing;
  }
});
</script>

<template>
  <div class="avatar relative mt-0.5 size-7 shrink-0"
    :class="{ live: streaming, animated, waiting, finished: animated && finished, failed: interrupt === 'error' }">
    <LogoMark v-if="!visible" />
    <Transition v-else name="expression" :css="animated">
      <img :key="face" :src="face" draggable="false" alt="Felix" :class="{ detail: face === ask || face === search || face === notes || face === pack }"
        class="absolute inset-0 size-full object-cover select-none" />
    </Transition>
  </div>
</template>

<style scoped>
.avatar { border-radius: 50%; background: var(--weak-card); }
.avatar img { border-radius: 50%; }
/* 场景图是半身像，头像里裁近，保持眼睛与原有头像同一比例。 */
.avatar img.detail { width: 124%; max-width: none; height: 124%; inset: -12%; clip-path: circle(40%); }
.avatar::after {
  content: '';
  position: absolute;
  inset: -2px;
  border-radius: 50%;
  pointer-events: none;
}
.live::after { border: 1.5px solid var(--status); }
.live.animated::after { animation: pulse 2.4s ease-in-out infinite; }
.waiting::after { border-color: var(--warning); }
.finished::after { border: 1.5px solid var(--success); }
.failed::after { border: 1.5px solid var(--error); }
.expression-enter-active, .expression-leave-active { transition: opacity .16s, transform .22s var(--ease-out-soft); }
.expression-enter-from { opacity: 0; transform: scale(.9); }
.expression-leave-to { opacity: 0; }
@keyframes pulse { 0%, 100% { opacity: .35; } 50% { opacity: 1; } }
</style>
