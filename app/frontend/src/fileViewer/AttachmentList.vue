<script setup lang="ts">
import { computed } from 'vue';
import { FileIcon, FolderIcon, ImageIcon } from '../components/icons';
import { useFileExists } from '../composables/useFileExists';
import { useImageThumbs } from '../composables/useImageThumbs';
import { fileActionLabel, isPhoto, useFileActions, type FileItem } from './actions';
import ViewerShell from './ViewerShell.vue';

const props = defineProps<{ entries: FileItem[] }>();
const emit = defineEmits<{ close: [] }>();
const files = useFileActions();
const { isMissing } = useFileExists(computed(() => props.entries.map(item => item.path)));
const thumbs = useImageThumbs(computed(() => props.entries.filter(isPhoto)));
</script>

<template>
  <ViewerShell :title="`消息附件 · ${entries.length}`" panel-class="attachment-list" close-label="关闭附件列表" @close="emit('close')">
    <ul class="scroll flex-1 min-h-0 overflow-y-auto overscroll-contain p-2 text-[13px]">
      <li v-for="(item, i) in entries" :key="i" class="flex items-center rounded-ctrl hover:bg-hover-overlay pr-2">
        <button type="button" class="flex flex-1 min-w-0 items-center gap-3 p-2 text-left rounded-ctrl"
          :title="item.path" @click="files.preview(item.path, entries)">
          <span class="size-9 shrink-0 grid place-items-center overflow-hidden rounded-ctrl bg-sidebar text-status">
            <img v-if="thumbs[item.path] && !isMissing(item.path)" :src="thumbs[item.path]" alt="" loading="lazy" class="size-9 object-cover" />
            <FolderIcon v-else-if="item.isDir" />
            <ImageIcon v-else-if="isPhoto(item)" />
            <FileIcon v-else />
          </span>
          <span class="flex-1 min-w-0 truncate" :class="{ 'line-through text-text-secondary': isMissing(item.path) }">{{ item.name }}</span>
          <span class="text-xs text-text-secondary shrink-0">{{ isMissing(item.path) ? '文件不存在' : fileActionLabel(item) }}</span>
        </button>
        <button v-if="!item.isDir" class="icon-btn" type="button" title="打开所在位置" :aria-label="`定位 ${item.name}`" @click="files.reveal(item.path)"><FolderIcon /></button>
      </li>
    </ul>
  </ViewerShell>
</template>

<style scoped>
:global(.dialog.preview-dialog.attachment-list:not(.is-full)) { width: min(540px, 90vw); }
</style>
