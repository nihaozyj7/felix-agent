<script setup lang="ts">
import { computed } from 'vue';
import type { QueuedSend } from '../types';

const props = defineProps<{
  /** 当前对话排队待发送的消息(按发送顺序) */
  queued: QueuedSend[];
  /** 立即发送:打断当前轮的回复,马上发出这一条 */
  onSendNow: (queueId: string) => void;
  /** 移出排队(放弃发送) */
  onRemove: (queueId: string) => void;
}>();

/** 队列非空才渲染(空队列不占任何高度) */
const visible = computed(() => props.queued.length > 0);
</script>

<template>
  <div v-if="visible" class="flex-none px-0.5 pb-1.5">
    <div class="rounded border border-border bg-sidebar px-2 py-1.5">
      <div class="flex items-center gap-1.5 pb-1 text-[11px] tracking-[0.02em] text-text-secondary">
        <span class="wait-dot"></span>
        <span>排队中 {{ queued.length }} 条 · 本轮回复结束后自动发送</span>
      </div>
      <ul class="flex flex-col gap-1">
        <li
          v-for="(q, i) in queued"
          :key="q.id"
          class="flex items-center gap-2 text-[11.5px] leading-normal"
        >
          <span class="flex-none w-4 text-right text-text-secondary tabular-nums">{{ i + 1 }}.</span>
          <span class="flex-1 min-w-0 truncate text-text" :title="q.text">
            {{ q.text }}
            <span v-if="q.images.length" class="text-text-secondary">[{{ q.images.length }} 张图]</span>
        <span v-if="q.videos && q.videos.length" class="text-text-secondary">[{{ q.videos.length }} 个视频]</span>
          </span>
          <button
            class="flex-none h-5 px-1.5 rounded border border-border text-[11px] text-status transition-colors hover:bg-hover-overlay"
            title="打断当前回复,立即发送这条消息"
            aria-label="立即发送"
            @click="onSendNow(q.id)"
          >
            立即发送
          </button>
          <button
            class="flex-none w-5 h-5 rounded border border-border text-[11px] leading-none text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
            title="移出排队"
            aria-label="移出排队"
            @click="onRemove(q.id)"
          >
            ×
          </button>
        </li>
      </ul>
    </div>
  </div>
</template>
