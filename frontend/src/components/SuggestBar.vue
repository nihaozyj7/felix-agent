<script setup lang="ts">
import { computed } from 'vue';

/* 后续推荐条:回复正常结束后,AI 猜的几句「用户接下来可能会发」的话。
 * 点击其中一条即作为新消息直接发送。 */
const props = defineProps<{
  /** 推荐文本(空 = 不渲染,不占高度) */
  items: string[];
  /** 点击某条推荐:直接发送这句 */
  onPick: (text: string) => void;
  /** 关掉本轮的推荐(不想看时收起) */
  onClose: () => void;
}>();

const visible = computed(() => props.items.length > 0);
</script>

<template>
  <div v-if="visible" class="flex-none px-0.5 pb-1.5">
    <div class="flex items-center gap-1.5 flex-wrap">
      <span class="text-[11px] text-text-secondary">接下来可能会说:</span>
      <button
        v-for="(item, i) in items"
        :key="i"
        class="max-w-[240px] px-2 py-1 rounded-full border border-border text-[11.5px] leading-normal text-text transition-colors hover:bg-hover-overlay hover:border-status truncate"
        :title="`点击直接发送:${item}`"
        @click="onPick(item)"
      >
        {{ item }}
      </button>
      <button
        class="flex-none w-4 h-4 rounded-full border border-border text-[10px] leading-none text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
        title="收起推荐"
        aria-label="收起推荐"
        @click="onClose()"
      >
        ×
      </button>
    </div>
  </div>
</template>
