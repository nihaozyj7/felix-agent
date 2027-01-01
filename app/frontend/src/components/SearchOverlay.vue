<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from 'vue';
import FelixHint from './FelixHint.vue';
import { SearchIcon, XSmallIcon } from './icons';

/** 一条搜索命中:消息所在对话 + 角色 + 匹配片段(高亮 match) */
export interface SearchHit {
  convId: string;
  convTitle: string;
  msgId: string;
  role: 'user' | 'ai';
  before: string;
  match: string;
  after: string;
}

const props = defineProps<{
  query: string;
  scope: 'current' | 'all';
  hits: SearchHit[];
  onQuery: (q: string) => void;
  onScope: (s: 'current' | 'all') => void;
  onSelect: (h: SearchHit) => void;
  onClose: () => void;
}>();

const inputRef = ref<HTMLInputElement | null>(null);
function broadenSearch() {
  props.onScope('all');
  inputRef.value?.focus();
}
onMounted(() => inputRef.value?.focus());

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <!-- 遮罩:点击空白关闭 -->
  <div class="fixed left-0 right-0 bottom-0 z-40" style="top: var(--titlebar-h, 42px)" v-dismiss="onClose" />
  <div
    class="fixed right-4 z-50 w-[420px] max-w-[92vw] flex flex-col bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
    style="top: calc(var(--titlebar-h, 42px) + 8px)"
  >
    <!-- 搜索框 -->
    <div class="flex-none flex items-center gap-2 px-3 py-2.5 border-b border-border">
      <SearchIcon class="text-text-secondary" />
      <input
        ref="inputRef"
        type="text"
        placeholder="搜索对话内容…"
        class="flex-1 min-w-0 bg-transparent border-none outline-none text-[13px] text-text placeholder:text-text-secondary"
        :value="query"
        @input="onQuery(($event.target as HTMLInputElement).value)"
        aria-label="搜索对话内容"
      />
      <button
        v-if="query"
        class="w-6 h-6 rounded flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="清除"
        aria-label="清除搜索"
        @click="onQuery('')"
      >
        <XSmallIcon />
      </button>
    </div>
    <!-- 范围切换 + 结果数 -->
    <div class="flex-none flex items-center gap-2 px-3 py-2 border-b border-border">
      <div class="seg">
        <button :class="{ on: scope === 'current' }" @click="onScope('current')">当前对话</button>
        <button :class="{ on: scope === 'all' }" @click="onScope('all')">全部对话</button>
      </div>
      <div class="flex-1"></div>
      <span class="text-[11px] text-text-secondary">{{ query.trim() ? `${hits.length} 条结果` : '' }}</span>
    </div>
    <!-- 结果列表 -->
    <div class="flex-1 min-h-0 overflow-y-auto p-1.5 scroll max-h-[420px]">
      <FelixHint v-if="!hits.length" scene="search"
        :title="query.trim() ? '没有匹配的消息' : '想找哪段对话？'"
        :detail="!query.trim() ? '输入消息里的关键词，比如文件名或报错片段。' : scope === 'all' ? '试试更短的关键词，或去掉标点再搜。' : ''">
        <button v-if="query.trim() && scope === 'current'" class="mt-1 text-link hover:underline" @click="broadenSearch">在全部对话中搜索 →</button>
      </FelixHint>
      <template v-else>
        <button
          v-for="h in hits"
          :key="`${h.convId}-${h.msgId}`"
          class="w-full text-left px-2.5 py-2 rounded hover:bg-hover-overlay"
          @click="onSelect(h)"
        >
          <div class="flex items-center gap-1.5 mb-0.5 min-w-0">
            <span
              class="flex-none text-[10px] leading-4 rounded px-1.5"
              :class="h.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"
            >{{ h.role === 'user' ? '我' : 'AI' }}</span>
            <span class="text-xs text-text-secondary whitespace-nowrap overflow-hidden text-ellipsis">{{ h.convTitle }}</span>
          </div>
          <div class="text-xs leading-normal text-text break-words">
            {{ h.before }}<span class="text-status font-semibold">{{ h.match }}</span>{{ h.after }}
          </div>
        </button>
      </template>
    </div>
  </div>
</template>
