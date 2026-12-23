<script setup lang="ts">
import type { Component } from 'vue';

defineProps<{
  title: string;
  icon: Component;
  note?: string;
}>();
</script>

<template>
  <section class="section" :aria-label="title">
    <header class="section-head">
      <h3 class="section-title">
        <span class="section-icon" aria-hidden="true"><component :is="icon" /></span>
        {{ title }}
      </h3>
      <span v-if="note" class="group-note">{{ note }}</span>
      <slot name="actions" />
    </header>
    <slot />
  </section>
</template>
