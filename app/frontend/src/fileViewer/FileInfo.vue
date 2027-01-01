<script setup lang="ts">
import { formatBytes } from '../utils/format';
import { useFileActions } from './actions';
import ViewerShell from './ViewerShell.vue';
import RevealButton from './RevealButton.vue';

defineProps<{ title: string; path: string; size: number }>();
const emit = defineEmits<{ close: [] }>();
const actions = useFileActions();
</script>

<template>
  <ViewerShell :title="title" @close="emit('close')">
    <div class="p-5 text-[13px]">
      <p>此文件暂不支持应用内预览 · {{ formatBytes(size) }}</p>
      <p class="mt-2 break-all select-text text-text-secondary">{{ path }}</p>
      <div class="mt-5 flex gap-2 justify-end">
        <RevealButton :path="path" />
        <button class="btn-outline small" @click="actions.external(path)">用默认程序打开</button>
      </div>
    </div>
  </ViewerShell>
</template>
