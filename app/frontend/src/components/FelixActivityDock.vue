<script setup lang="ts">
import { computed, inject } from 'vue';
import { mascotWaitingKey, useMascot } from '../composables/useMascot';
import { type FelixActivity, returnToLatest } from '../utils/felixActivity';
import { ArrowDownIcon } from './icons';

const props = defineProps<{ activity: FelixActivity | null }>();
defineEmits<{ jump: [] }>();
const { animated, visible } = useMascot();
const waiting = inject(mascotWaitingKey, null);
const face = computed(() => (props.activity ?? returnToLatest).face);
</script>

<template>
  <button type="button" class="jump rounded-card" :class="{ animated }" title="滚动到底部" aria-label="滚动到底部"
    :aria-description="activity?.label" @click="$emit('jump')">
    <img v-if="visible && !waiting" :key="face" :src="face" alt="" draggable="false" />
    <span v-if="activity" class="state">{{ activity.label }}</span>
    <span class="action">{{ returnToLatest.label }}<ArrowDownIcon aria-hidden="true" /></span>
  </button>
</template>

<style scoped>
.jump, .action { display: flex; align-items: center; }
.jump {
  position: absolute;
  bottom: 6px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 10;
  width: max-content;
  height: 40px;
  gap: 8px;
  padding: 0 12px;
  font-size: 12px;
  color: var(--text);
  user-select: none;
  background: var(--sidebar);
  border: 1px solid var(--border);
  box-shadow: 0 3px 12px color-mix(in srgb, var(--text) 11%, transparent);
  transition: background-color .16s, border-color .16s;
}
.jump img { width: 34px; height: 34px; margin-left: -7px; object-fit: contain; transform-origin: bottom; }
.jump:hover { background: var(--default); border-color: color-mix(in srgb, var(--status) 55%, var(--border)); }
.state { padding-right: 9px; border-right: 1px solid var(--border); line-height: 1.2; }
.action { color: var(--link); gap: 4px; font-weight: 500; }
.action svg { width: 15px; height: 15px; }
.animated img { animation: settle .26s var(--ease-out-soft); }
@keyframes settle { from { transform: scale(.9); } }
</style>
