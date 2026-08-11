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
  <aside class="sidebar" :style="style">
    <div class="sidebar-top">
      <div class="qs-search">
        <SearchIcon />
        <input
          type="text"
          placeholder="搜索对话…"
          :value="search"
          @input="onSearch(($event.target as HTMLInputElement).value)"
          aria-label="搜索对话"
        />
        <button
          class="qs-clear"
          :class="{ show: search }"
          aria-label="清除搜索"
          @click="clearSearch"
        >
          <XSmallIcon />
        </button>
      </div>
      <button class="btn-new" @click="onNew">
        <PlusIcon />
        新建对话
      </button>
    </div>
    <nav class="convo-list scroll">
      <div v-if="filtered.length === 0" class="list-empty">
        {{ search.trim() ? '没有匹配的对话' : '还没有对话,点上方新建吧' }}
      </div>
      <template v-else>
        <div v-for="g in groups" :key="g.name" class="convo-group">
          <div class="group-head">
            <span>{{ g.name }}</span>
          </div>
          <button
            v-for="c in g.items"
            :key="c.id"
            class="convo-item"
            :class="{ active: c.id === activeId }"
            @click="onSelect(c.id)"
          >
            <div class="convo-title-row">
              <span class="convo-title">{{ c.title }}</span>
              <span class="convo-time">{{ c.time }}</span>
            </div>
            <span
              class="convo-del"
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
