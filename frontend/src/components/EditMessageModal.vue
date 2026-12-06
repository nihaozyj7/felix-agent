<script setup lang="ts">
/**
 * 编辑回复内容弹层。
 *
 * 早期编辑表单内联在气泡里(textarea 只有 60px 高),长回复基本没法改;
 * 这里改成独占弹层:大尺寸输入区 + 字数与快捷键提示 + 取消/保存。
 * 弹层经 Portal 挂到 body(消息列表启用了 content-visibility,
 * 否则 fixed 定位会跟着消息容器走);由 App.vue 以 defineAsyncComponent 懒加载,
 * 只在打开时才解析与挂载。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue';
import Portal from './Portal.vue';
import { CloseIcon } from './icons';

const props = defineProps<{
  /** 初始文本(当前回复的正文) */
  text: string;
  onClose: () => void;
  onSave: (text: string) => void;
}>();

const draft = ref(props.text);
const taRef = ref<HTMLTextAreaElement | null>(null);

/** 内容是否有改动(没改动时「保存」禁用,避免一次无意义的写入) */
const changed = computed(() => draft.value !== props.text);
const chars = computed(() => draft.value.length);

const close = () => props.onClose();
const save = () => {
  if (!changed.value) {
    props.onClose();
    return;
  }
  props.onSave(draft.value);
};

/** Esc 关闭;Ctrl/Cmd + Enter 保存 */
const onKeydown = (e: KeyboardEvent) => {
  if (e.key === 'Escape') {
    e.preventDefault();
    close();
    return;
  }
  if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
    e.preventDefault();
    save();
  }
};

onMounted(() => {
  window.addEventListener('keydown', onKeydown);
  /* 聚焦并把光标放到末尾,方便接着改 */
  nextTick(() => {
    const el = taRef.value;
    if (!el) return;
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
  });
});
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown));
</script>

<template>
  <Portal>
    <div class="overlay" v-dismiss="close">
      <div class="dialog" style="width: min(860px, 92vw); height: min(72vh, 660px)" @click.stop>
        <div class="dialog-head">
          <span class="flex-1 min-w-0 overflow-hidden text-ellipsis whitespace-nowrap">编辑回复内容</span>
          <button class="icon-btn" aria-label="关闭" @click="close">
            <CloseIcon />
          </button>
        </div>
        <div class="dialog-body">
          <textarea
            ref="taRef"
            v-model="draft"
            class="edit-msg-input scroll"
            spellcheck="false"
            placeholder="回复内容"
          />
          <div class="flex items-center gap-2 px-3.5 py-2.5 border-t border-border">
            <span class="text-[11.5px] text-text-secondary"> {{ chars }} 字 · Ctrl + Enter 保存 · Esc 取消 </span>
            <div class="flex-1"></div>
            <button class="btn-outline" @click="close">取消</button>
            <button class="btn-solid" :disabled="!changed" @click="save">保存</button>
          </div>
        </div>
      </div>
    </div>
  </Portal>
</template>
