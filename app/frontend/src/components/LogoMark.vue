<script setup lang="ts">
import logoUrl from '../assets/logo.svg';

defineProps<{
  /** 无障碍替代文本(默认「Felix」) */
  alt?: string;
}>();
</script>

<template>
  <img :src="logoUrl" :alt="alt ?? 'Felix'" class="logo-mark" draggable="false" />
</template>

<style scoped>
.logo-mark {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: contain;
  user-select: none;
  -webkit-user-drag: none;
}
</style>
