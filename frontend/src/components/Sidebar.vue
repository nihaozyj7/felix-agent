<script setup lang="ts">
import { computed } from 'vue';
import type { CSSProperties } from 'vue';
import type { Conversation } from '../types';
import { GROUP_ORDER } from '../types';
import { PlusIcon, SearchIcon, XSmallIcon } from './icons';

const props = defineProps<{
  conversations: Conversation[];
  activeId: string | null;
  search: string;
  style?: CSSProperties;
  onSearch: (q: string) => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
}>();

const q = computed(() => props.search.trim().toLowerCase());
const filtered = computed(() =>
  props.conversations.filter(
    (c) => !q.value || c.title.toLowerCase().includes(q.value) || c.summary.toLowerCase().includes(q.value)
  )
);
/** 按分组顺序预分组,只保留有内容的组(避免模板里重复 filter) */
const groups = computed(() =>
  GROUP_ORDER.map((g) => ({ name: g, items: filtered.value.filter((c) => c.group === g) })).filter(
    (x) => x.items.length > 0
  )
);

const clearSearch = () => {
  props.onSearch('');
  document.querySelector<HTMLInputElement>('.qs-search input')?.focus();
};
</script>

<template>
  <aside class="w-[280px] flex-none bg-sidebar flex flex-col min-h-0" :style="style">
    <div class="px-2.5 pt-2.5 pb-1.5 flex flex-col gap-2">
      <div class="flex items-center gap-1.5 h-8 px-2 bg-default border border-border rounded text-text-secondary transition-[border-color] focus-within:border-status">
        <SearchIcon />
        <input
          type="text"
          placeholder="搜索对话…"
          class="flex-1 min-w-0 bg-transparent border-none outline-none text-[13px] text-text placeholder:text-text-secondary"
          :value="search"
          @input="onSearch(($event.target as HTMLInputElement).value)"
          aria-label="搜索对话"
        />
        <button
          class="w-5 h-5 rounded-[3px] flex-none flex items-center justify-center text-text-secondary hover:bg-button-hover hover:text-white"
          :class="search ? 'flex' : 'hidden'"
          aria-label="清除搜索"
          @click="clearSearch"
        >
          <XSmallIcon />
        </button>
      </div>
      <button
        class="flex items-center justify-center gap-1.5 h-8 rounded border border-border text-[13px] text-text transition-colors hover:bg-hover-overlay hover:border-status"
        @click="onNew"
      >
        <PlusIcon />
        新建对话
      </button>
    </div>
    <nav class="flex-1 overflow-y-auto px-1.5 pb-2.5 min-h-0 scroll">
      <div v-if="filtered.length === 0" class="px-3 py-6 text-center text-[13px] text-text-secondary">
        {{ search.trim() ? '没有匹配的对话' : '还没有对话,点上方新建吧' }}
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
            :class="c.id === activeId ? 'bg-active-bg border-l-active-border hover:bg-active-bg-hover' : 'hover:bg-hover-overlay'"
            @click="onSelect(c.id)"
          >
            <div class="flex items-center justify-between gap-2 w-full min-w-0">
              <span class="text-[13px] font-medium leading-[1.4] whitespace-nowrap overflow-hidden text-ellipsis pr-[22px]">{{ c.title }}</span>
              <span class="flex-none text-[10px] tracking-[0.01em] text-text-secondary whitespace-nowrap pr-[22px]">{{ c.time }}</span>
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
