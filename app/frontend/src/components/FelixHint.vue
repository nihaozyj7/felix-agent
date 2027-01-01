<script setup lang="ts">
import FelixScene from './FelixScene.vue';

defineProps<{ scene: 'search' | 'notes' | 'ask' | 'pack'; title: string; detail?: string }>();
</script>

<template>
  <div class="flex items-center justify-center gap-4 px-3 py-4">
    <FelixScene :scene="scene" class="size-20" />
    <div class="min-w-0 text-left text-xs leading-5 text-text-secondary">
      <div class="text-[13px] font-medium text-text">{{ title }}</div>
      <p v-if="detail" class="mt-1">{{ detail }}</p>
      <slot />
    </div>
  </div>
</template>
