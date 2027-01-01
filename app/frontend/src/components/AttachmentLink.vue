<script setup lang="ts">
import { computed } from 'vue';
import type { MessageFile, MessageImage } from '../types';
import { useFileActions } from '../fileViewer/actions';

const props = defineProps<{ images?: MessageImage[]; files?: MessageFile[] }>();
const count = computed(() => (props.images?.length || 0) + (props.files?.length || 0));
const actions = useFileActions();
function show() {
  actions.list([
    ...(props.images ?? []).map(({ name, path }) => ({ name, path, image: true })),
    ...(props.files ?? []).map(({ name, path, isDir }) => ({ name, path, isDir })),
  ]);
}
</script>

<template>
  <button v-if="count" type="button" class="attachment-link whitespace-nowrap font-medium hover:underline underline-offset-4 rounded-xs"
    title="查看全部附件" aria-haspopup="dialog" @click.stop="show" @keydown.enter.stop><slot />【{{ count }}个附件】</button>
</template>
