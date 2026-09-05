<script setup lang="ts">
import { computed } from 'vue';
import type { CSSProperties } from 'vue';
import type { Conversation } from '../types';
import { GROUP_ORDER } from '../types';
import { ChatBubbleIcon, FolderIcon, XSmallIcon } from './icons';

const props = defineProps<{
  conversations: Conversation[];
  activeId: string | null;
  style?: CSSProperties;
  onOpenFolder: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
}>();

/** 按分组顺序预分组,只保留有内容的组(避免模板里重复 filter) */
const groups = computed(() =>
  GROUP_ORDER.map((g) => ({ name: g, items: props.conversations.filter((c) => c.group === g) })).filter(
    (x) => x.items.length > 0
  )
);

/** 该对话是否有流式回复在进行(接收或打字机播放中)→ 显示活跃绿点 */
const convActive = (c: Conversation) => !!c.messages?.some((m) => m.streaming);
</script>

<template>
  <aside class="w-[280px] flex-none bg-sidebar flex flex-col min-h-0" :style="style">
    <div class="px-2.5 pt-2.5 pb-1.5 flex gap-2">
      <button
        class="flex-1 flex items-center justify-center gap-1.5 h-8 rounded border border-border text-[13px] leading-none text-text transition-colors hover:bg-hover-overlay hover:border-status"
        title="打开文件夹(新工作区与新对话)"
        aria-label="打开文件夹"
        @click="onOpenFolder"
      >
        <FolderIcon class="shrink-0" />
        <span>打开文件夹</span>
      </button>
      <button
        class="flex-1 flex items-center justify-center gap-1.5 h-8 rounded border border-border text-[13px] leading-none text-text transition-colors hover:bg-hover-overlay hover:border-status"
        @click="onNew"
      >
        <ChatBubbleIcon class="shrink-0" />
        <span>新对话</span>
      </button>
    </div>
    <nav class="flex-1 overflow-y-auto px-1.5 pb-2.5 min-h-0 scroll">
      <div v-if="conversations.length === 0" class="px-3 py-6 text-center text-[13px] text-text-secondary">
        还没有对话,点上方新建吧
      </div>
      <template v-else>
        <div v-for="g in groups" :key="g.name" class="mt-2.5 first:mt-1">
          <div class="flex items-center justify-between px-1.5 pb-1 text-[11px] tracking-[0.02em] text-text-secondary">
            <span>{{ g.name }}</span>
          </div>
          <button
            v-for="c in g.items"
            :key="c.id"
            class="group relative flex flex-col gap-0.5 w-full text-left px-2 py-1.5 mb-0.5 rounded border-l-2 border-transparent font-bubble transition-colors"
            :class="[
              c.id === activeId ? 'bg-active-bg border-l-active-border hover:bg-active-bg-hover' : 'hover:bg-hover-overlay',
              convActive(c) ? 'conv-running' : '',
            ]"
            @click="onSelect(c.id)"
          >
            <!-- 运行中:粒子沿条目边框环绕(彗尾光效) -->
            <span v-if="convActive(c)" class="run-orbit" title="正在生成" aria-hidden="true" />
            <div class="flex items-center justify-between gap-2 w-full min-w-0">
              <span class="text-[13px] font-medium leading-[1.4] whitespace-nowrap overflow-hidden text-ellipsis pr-[22px]">{{ c.title }}</span>
              <span class="flex-none flex items-center gap-1.5 text-[10px] tracking-[0.01em] text-text-secondary whitespace-nowrap pr-[22px]">
                {{ c.time }}
              </span>
            </div>
            <span
              class="absolute right-1 top-1/2 -translate-y-1/2 w-5 h-5 rounded-[3px] flex items-center justify-center text-text-secondary opacity-0 group-hover:opacity-100 focus-visible:opacity-100 transition-opacity hover:bg-[rgba(255,0,0,0.12)] hover:text-error"
              role="button"
              tabindex="0"
              aria-label="删除对话"
              @click.stop="onDelete(c.id)"
              @keydown.enter.prevent.stop="onDelete(c.id)"
              @keydown.space.prevent.stop="onDelete(c.id)"
            >
              <XSmallIcon />
            </span>
          </button>
        </div>
      </template>
    </nav>
  </aside>
</template>

<style scoped>
/* 运行中对话项:粒子沿条目边框环绕的光效。
 * 用 conic-gradient 亮尾 + @property 角度动画驱动旋转,mask 只留边框环。
 * WebView2(Chromium)支持 @property 与 mask-composite。 */
@property --run-angle {
  syntax: '<angle>';
  initial-value: 0deg;
  inherits: false;
}
.conv-running {
  position: relative;
}
.run-orbit {
  position: absolute;
  inset: -1px;
  border-radius: 5px;
  padding: 1.5px;
  background: conic-gradient(
    from var(--run-angle),
    transparent 0deg,
    transparent 250deg,
    color-mix(in srgb, var(--success) 55%, transparent) 300deg,
    var(--success) 345deg,
    var(--stat-in) 358deg,
    transparent 360deg
  );
  -webkit-mask: linear-gradient(#fff 0 0) content-box, linear-gradient(#fff 0 0);
  -webkit-mask-composite: xor;
  mask: linear-gradient(#fff 0 0) content-box, linear-gradient(#fff 0 0);
  mask-composite: exclude;
  animation: run-spin 1.6s linear infinite;
  pointer-events: none;
}
@keyframes run-spin {
  from {
    --run-angle: 45deg;
  }
  to {
    /* 45deg 起始 = 右上角出发(conic-gradient 0deg 指向正上方),每圈回到角落 */
    --run-angle: 405deg;
  }
}
</style>
