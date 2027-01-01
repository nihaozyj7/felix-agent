<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue';
import { mascotWaitingKey, useMascot } from '../composables/useMascot';
import type { ChatMessage } from '../types';
import { felixActivity, felixResult, returnToLatest } from '../utils/felixActivity';
import { ArrowDownIcon } from './icons';

const props = defineProps<{ message: ChatMessage; atBottom: boolean }>();
defineEmits<{ jump: [] }>();
const { animated, visible } = useMascot();
const waiting = inject(mascotWaitingKey, null);
const live = computed(() => props.message.role === 'ai' && !!props.message.streaming);

// 组件按对话和尾消息重建。只响应亲历的收尾，不给历史消息补播完成提示。
const result = ref<ReturnType<typeof felixResult> | null>(null);
watch(live, running => {
  result.value = running ? null : felixResult(props.message);
});
// 上翻时一直保留结果，回到底部才开始计时；阅读过程中按钮不会突然变短。
watch([result, () => props.atBottom], ([finished, bottom], _, onCleanup) => {
  if (!bottom || !finished) return;
  const timer = window.setTimeout(() => { result.value = null; }, 2800);
  onCleanup(() => window.clearTimeout(timer));
});

const activity = computed(() => live.value ? felixActivity(props.message, waiting?.value) : result.value);
const face = computed(() => (activity.value ?? returnToLatest).face);
// 等待时由授权或表单面板接棒。预留高度不随上翻/贴底切换，以免改变滚动判定。
const docked = computed(() => !!activity.value && !waiting?.value);
</script>

<template>
  <div class="activity-dock" :class="{ docked, animated }">
    <button v-if="!atBottom" type="button" class="jump rounded-card" title="滚动到底部" aria-label="滚动到底部"
      :aria-description="activity?.label" @click="$emit('jump')">
      <img v-if="visible && !waiting" :key="face" :src="face" alt="" draggable="false" />
      <span v-if="activity" class="state">{{ activity.label }}</span>
      <span class="action">{{ returnToLatest.label }}<ArrowDownIcon aria-hidden="true" /></span>
    </button>
    <div v-else-if="docked && activity" class="working" role="status">
      <img v-if="visible" :key="face" :src="face" alt="" draggable="false" />
      <span class="font-semibold">Felix</span>
      <span class="text-text-secondary">{{ activity.label }}</span>
      <span v-if="live" class="beats" aria-hidden="true"><i></i><i></i><i></i></span>
    </div>
  </div>
</template>

<style scoped>
.activity-dock { flex: none; height: 0; position: relative; font-size: 12px; user-select: none; }
.docked { height: 42px; }
.working, .jump, .action, .beats { display: flex; align-items: center; }
.working, .jump { gap: 8px; color: var(--text); width: max-content; }
.working { height: 100%; margin-left: 19px; }
img { width: 42px; height: 42px; object-fit: contain; transform-origin: bottom; }
.beats { gap: 3px; color: var(--status); }
.beats i { width: 4px; height: 4px; border-radius: 50%; background: currentColor; }
.beats i:nth-child(2) { opacity: .7; animation-delay: .16s; }
.beats i:nth-child(3) { opacity: .45; animation-delay: .32s; }
.jump {
  position: absolute;
  bottom: 6px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 10;
  height: 40px;
  padding: 0 12px;
  background: var(--sidebar);
  border: 1px solid var(--border);
  box-shadow: 0 3px 12px color-mix(in srgb, var(--text) 11%, transparent);
  transition: background-color .16s, border-color .16s;
}
.jump img { width: 34px; height: 34px; margin-left: -7px; }
.jump:hover { background: var(--default); border-color: color-mix(in srgb, var(--status) 55%, var(--border)); }
.state { padding-right: 9px; border-right: 1px solid var(--border); line-height: 1.2; }
.action { color: var(--link); gap: 4px; font-weight: 500; }
.action svg { width: 15px; height: 15px; }
.animated .working { animation: arrive .24s var(--ease-out-soft); }
.animated img { animation: settle .26s var(--ease-out-soft); }
.animated .beats i { animation-name: pulse; animation-duration: 1.6s; animation-iteration-count: infinite; }
@keyframes arrive { from { opacity: 0; transform: translateY(4px); } }
@keyframes settle { from { transform: scale(.9); } }
@keyframes pulse { 0%, 60%, 100% { opacity: .35; } 30% { opacity: 1; } }
</style>
