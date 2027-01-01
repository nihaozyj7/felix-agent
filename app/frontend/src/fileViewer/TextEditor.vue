<script setup lang="ts">
import { onMounted, ref } from 'vue';
const text = defineModel<string>({ required: true });
const props = defineProps<{ focusEnd?: boolean }>();
const input = ref<HTMLTextAreaElement>();
onMounted(() => {
  const el = input.value;
  if (!props.focusEnd || !el) return;
  el.focus();
  el.setSelectionRange(el.value.length, el.value.length);
});
</script>

<template>
  <textarea ref="input" v-model="text" spellcheck="false" />
</template>
