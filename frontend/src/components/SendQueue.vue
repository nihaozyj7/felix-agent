<script setup lang="ts">
import { computed, nextTick, ref } from 'vue';
import type { QueuedSend } from '../types';

const props = defineProps<{
  /** 当前对话排队待发送的消息(按发送顺序) */
  queued: QueuedSend[];
  /** 本轮回复是否仍在进行(决定按钮是「引导」还是「发送」、以及头部提示语) */
  busy: boolean;
  /** 把某条排队消息作为「引导」投递给进行中的回复(不打断本轮);空闲时等同发送 */
  onGuide: (queueId: string, asGuide: boolean) => void;
  /** 移出排队(放弃发送) */
  onRemove: (queueId: string) => void;
  /** 改写某条排队消息的正文;返回 false 表示没保存(文本为空) */
  onUpdate: (queueId: string, text: string) => boolean;
}>();

/** 队列非空才渲染(空队列不占任何高度) */
const visible = computed(() => props.queued.length > 0);
const autoCount = computed(() => props.queued.filter(q => !q.manual).length);

/* 行内编辑:同一时刻只编辑一条;草稿留在本组件(不必回写队列也能改) */
const editingId = ref('');
const draft = ref('');
const rootRef = ref<HTMLElement | null>(null);

const startEdit = async (q: QueuedSend) => {
  editingId.value = q.id;
  draft.value = q.text;
  await nextTick();
  const ta = rootRef.value?.querySelector('textarea');
  ta?.focus();
  ta?.setSelectionRange(ta.value.length, ta.value.length);
};

/** 保存:交给上游写回队列(空文本会被拒绝,保持编辑态让用户补上) */
const saveEdit = () => {
  if (!editingId.value) return;
  if (props.onUpdate(editingId.value, draft.value)) editingId.value = '';
};

const cancelEdit = () => {
  editingId.value = '';
};
</script>

<template>
  <!-- 左右内边距与输入面板同一档(Composer 外层 px-2):两者左边缘齐平,不再贴到面板边 -->
  <div v-if="visible" ref="rootRef" class="flex-none px-2 pb-1.5">
    <div class="rounded border border-border bg-sidebar px-2 py-1.5">
      <div class="flex items-center gap-1.5 pb-1 text-[11px] tracking-[0.02em] text-text-secondary">
        <span class="wait-dot"></span>
        <span v-if="busy && autoCount">排队中 {{ autoCount }} 条 · 本轮回复结束后自动发送</span>
        <span v-else-if="busy">未送达的引导 · 可手动重新引导</span>
        <span v-else>待发送 {{ queued.length }} 条 · 可手动发出</span>
      </div>
      <ul class="flex flex-col gap-1">
        <li
          v-for="(q, i) in queued"
          :key="q.id"
          class="flex flex-col gap-1 text-[11.5px] leading-normal"
        >
          <!-- 编辑态:改成一条可保存的草稿(Enter 保存 / Esc 取消) -->
          <div v-if="editingId === q.id" class="flex items-start gap-2">
            <span class="flex-none w-4 pt-1 text-right text-text-secondary tabular-nums">{{ i + 1 }}.</span>
            <textarea
              v-model="draft"
              rows="2"
              class="flex-1 min-w-0 resize-none rounded border border-border bg-default px-1.5 py-1 text-[11.5px] leading-normal text-text outline-none focus:border-status"
              placeholder="修改这条排队消息(Enter 保存,Esc 取消)"
              @keydown.enter.exact.prevent="saveEdit"
              @keydown.esc.prevent="cancelEdit"
            ></textarea>
            <button
              class="flex-none h-5 px-1.5 rounded border border-border text-[11px] text-status transition-colors hover:bg-hover-overlay disabled:opacity-50 disabled:cursor-not-allowed"
              :disabled="!draft.trim()"
              title="保存修改(Enter)"
              aria-label="保存修改"
              @click="saveEdit"
            >
              保存
            </button>
            <button
              class="flex-none h-5 px-1.5 rounded border border-border text-[11px] text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
              title="放弃修改(Esc)"
              aria-label="取消修改"
              @click="cancelEdit"
            >
              取消
            </button>
          </div>
          <!-- 展示态 -->
          <div v-else class="flex items-center gap-2">
            <span class="flex-none w-4 text-right text-text-secondary tabular-nums">{{ i + 1 }}.</span>
            <span class="flex-1 min-w-0 truncate text-text" :title="q.text">
              <span v-if="q.manual" class="text-text-secondary">[引导未送达，不自动发送]</span>
              {{ q.text }}
              <span v-if="q.images.length" class="text-text-secondary">[{{ q.images.length }} 张图]</span>
              <span v-if="q.files && q.files.length" class="text-text-secondary">[{{ q.files.length }} 个附件]</span>
            </span>
            <button
              class="flex-none h-5 px-1.5 rounded border border-border text-[11px] text-status transition-colors hover:bg-hover-overlay"
              :title="busy ? '作为引导投递给正在进行的回复:不打断本轮,模型下一次请求时读到这条' : '发送这条消息'"
              :aria-label="busy ? '引导' : '发送'"
              @click="onGuide(q.id, busy)"
            >
              {{ busy ? '引导' : '发送' }}
            </button>
            <button
              class="flex-none h-5 px-1.5 rounded border border-border text-[11px] text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
              title="修改这条排队消息"
              aria-label="修改"
              @click="startEdit(q)"
            >
              改
            </button>
            <button
              class="flex-none w-5 h-5 rounded border border-border text-[11px] leading-none text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
              title="移出排队"
              aria-label="移出排队"
              @click="onRemove(q.id)"
            >
              ×
            </button>
          </div>
        </li>
      </ul>
    </div>
  </div>
</template>
