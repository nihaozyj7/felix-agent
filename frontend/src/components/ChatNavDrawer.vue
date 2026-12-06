<script setup lang="ts">
/**
 * 对话记录抽屉:从消息区右侧滑出,列出全部消息,点一条跳到该条并关闭。
 * 由位置指示器顶部的导航按钮打开(见 ChatNavRail.vue),不再是输入区上方的浮层:
 * 长对话里列表需要一屏高度,浮层压在输入区上方既挡正文又放不下几条。
 */
import { onBeforeUnmount, onMounted } from 'vue';
import type { ChatMessage } from '../types';
import { segmentsToText } from '../streamModel';

const props = defineProps<{
  messages: ChatMessage[];
  /** 当前阅读位置(高亮,打开时滚到可见) */
  activeIndex: number;
  onJump: (msgId: string) => void;
  onClose: () => void;
}>();

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));

/** 列表项的正文预览(优先段模型:流式消息正文在 segments 里) */
const previewOf = (m: ChatMessage): string =>
  m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
</script>

<template>
  <div class="absolute inset-0 z-30 flex justify-end">
    <div class="flex-1 bg-[rgba(0,0,0,0.26)] nav-drawer-veil" v-dismiss="onClose" />
    <div class="nav-drawer w-[320px] max-w-[82%] h-full bg-bg border-l border-border flex flex-col overflow-hidden" role="dialog" aria-label="对话记录">
      <div class="flex-none flex items-center gap-2 px-3 h-9 border-b border-border">
        <span class="text-xs font-semibold">对话记录</span>
        <span class="text-[11px] text-text-secondary">{{ messages.length }} 条</span>
        <div class="flex-1"></div>
        <button
          class="w-6 h-6 rounded flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
          title="关闭( Esc )"
          aria-label="关闭对话记录"
          @click="onClose"
        >
          ✕
        </button>
      </div>
      <div class="flex-1 min-h-0 overflow-y-auto p-1 scroll">
        <div v-if="messages.length === 0" class="px-3 py-[18px] text-center text-[13px] text-text-secondary">暂无消息</div>
        <button
          v-for="(m, i) in messages"
          :key="m.id"
          class="flex items-start gap-2 w-full text-left px-2 py-1.5 rounded hover:bg-hover-overlay"
          :class="i === activeIndex ? 'bg-hover-overlay' : ''"
          :title="`跳到第 ${i + 1} 条`"
          @click="onJump(m.id)"
        >
          <span
            class="flex-none mt-px text-[10px] leading-4 rounded px-1.5"
            :class="m.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"
          >{{ m.role === 'user' ? '我' : 'AI' }}</span>
          <span class="text-xs leading-normal text-text line-clamp-2 break-words">
            {{ previewOf(m) || (m.role === 'user' ? '(空)' : '(空回复)') }}
          </span>
        </button>
      </div>
    </div>
  </div>
</template>
