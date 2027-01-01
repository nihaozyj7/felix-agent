<script setup lang="ts">
import { computed, ref } from 'vue';
import Portal from '../components/Portal.vue';
import { CloseIcon, CollapseIcon, ExpandIcon } from '../components/icons';
import { useViewerKeys } from './keys';

const props = defineProps<{
  title: string;
  panelClass?: string;
  startFull?: boolean;
  closeLabel?: string;
}>();
const emit = defineEmits<{ close: []; shortcut: [KeyboardEvent]; wheel: [WheelEvent] }>();
const full = ref(!!props.startFull);
const toggleLabel = computed(() => full.value ? '退出全屏' : '全屏预览');
const close = () => emit('close');
useViewerKeys(event => {
  if (event.key !== 'Escape') return emit('shortcut', event);
  event.preventDefault();
  event.stopImmediatePropagation();
  if (full.value) full.value = false;
  else close();
});
</script>

<template>
  <Portal>
    <div class="overlay" v-dismiss="close" @wheel="emit('wheel', $event)">
      <div class="dialog preview-dialog" :class="[panelClass, { 'is-full': full }]" role="dialog" :aria-label="title" @click.stop>
        <div class="dialog-head gap-2">
          <span class="flex-1 min-w-0 truncate text-[13px] font-semibold" :title="title"><slot name="title">{{ title }}</slot></span>
          <div class="flex-none flex items-center gap-1.5">
            <slot name="actions" />
            <button type="button" class="icon-btn" :title="toggleLabel" :aria-label="toggleLabel" @click="full = !full">
              <CollapseIcon v-if="full" />
              <ExpandIcon v-else />
            </button>
            <button type="button" class="icon-btn" :aria-label="closeLabel || '关闭预览'" title="关闭" @click="close"><CloseIcon /></button>
          </div>
        </div>
        <slot />
      </div>
    </div>
  </Portal>
</template>

<style scoped>
.dialog.preview-dialog.has-height:not(.is-full) {
  width: min(860px, 92vw);
  height: min(72vh, 660px);
  max-height: none;
}
</style>
