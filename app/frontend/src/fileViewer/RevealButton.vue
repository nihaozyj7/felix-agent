<script setup lang="ts">
import { FolderIcon } from '../components/icons';
import { useFileActions } from './actions';

defineProps<{ path: string }>();
const actions = useFileActions();
</script>

<template>
  <button type="button" class="btn-outline small inline-flex items-center gap-1 shrink-0"
    title="在资源管理器中打开并选中文件" @click.stop="actions.reveal(path)">
    <FolderIcon /> 所在位置
  </button>
</template>
