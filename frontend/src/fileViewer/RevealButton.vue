<script setup lang="ts">
import { ref, watch } from 'vue';
import { FolderIcon } from '../components/icons';
import { revealFile } from './index';

const props = defineProps<{ path: string }>();
const error = ref('');
watch(() => props.path, () => { error.value = ''; });
async function reveal() {
  const path = props.path;
  const message = await revealFile(path);
  if (props.path === path) error.value = message;
}
</script>

<template>
  <span v-if="error" role="alert" class="text-xs">{{ error }}</span>
  <button type="button" class="btn-outline small inline-flex items-center gap-1 shrink-0"
    title="在资源管理器中打开并选中文件" @click.stop="reveal">
    <FolderIcon /> 所在位置
  </button>
</template>
