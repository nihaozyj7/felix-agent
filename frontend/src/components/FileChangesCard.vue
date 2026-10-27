<script setup lang="ts">
import { computed, ref } from 'vue';
import type { WailsWorkspaceDiff } from '../wails.d';

/**
 * 对话结束自动 diff 的可折叠变更卡片:
 * 默认折叠整个卡片;展开后显示文件列表(路径 + 新增/删除行数),
 * 每个文件可再展开查看 unified diff(逐行着色)。
 * 文件列表默认只展示前 DEFAULT_VISIBLE 个,其余折叠,底部按钮切换展开/收起。
 * 仅本轮展示,不随对话消息持久化。
 */
const props = defineProps<{ diff: WailsWorkspaceDiff }>();

/** 默认展示的文件条数,超出部分折叠在「展开其余 N 个文件」里 */
const DEFAULT_VISIBLE = 3;

const cardOpen = ref(false);
const openPaths = ref<Set<string>>(new Set());
/** 文件列表是否已展开全部(默认只显示前 DEFAULT_VISIBLE 个) */
const allOpen = ref(false);

/** 被折叠的文件数量(为 0 时不显示底部按钮) */
const hiddenCount = computed(() => Math.max(0, props.diff.files.length - DEFAULT_VISIBLE));
/** 当前实际渲染的文件列表 */
const visibleFiles = computed(() =>
  allOpen.value ? props.diff.files : props.diff.files.slice(0, DEFAULT_VISIBLE)
);

const togglePath = (path: string) => {
  const next = new Set(openPaths.value);
  if (next.has(path)) next.delete(path);
  else next.add(path);
  openPaths.value = next;
};

/** 单行 diff 着色分类 */
function diffClass(line: string): string {
  if (line.startsWith('@@')) return 'fc-diff-hunk';
  if (
    line.startsWith('+++') ||
    line.startsWith('---') ||
    line.startsWith('diff ') ||
    line.startsWith('index ')
  )
    return 'fc-diff-meta';
  if (line.startsWith('+')) return 'fc-diff-add';
  if (line.startsWith('-')) return 'fc-diff-del';
  return '';
}
</script>

<template>
  <div class="file-changes-card">
    <button
      class="file-changes-head"
      @click="cardOpen = !cardOpen"
      :title="cardOpen ? '折叠' : '展开'"
    >
      <span class="fc-chevron" :class="{ open: cardOpen }">▸</span>
      <span class="fc-head-title">本轮文件变更</span>
      <span class="fc-head-count">{{ diff.total }} 个文件</span>
    </button>
    <div v-if="cardOpen" class="file-changes-body">
      <div v-for="f in visibleFiles" :key="f.path" class="fc-file">
        <button class="fc-file-row" @click="togglePath(f.path)" :title="f.path">
          <span class="fc-chevron" :class="{ open: openPaths.has(f.path) }">▸</span>
          <span class="fc-path">{{ f.path }}</span>
          <span class="fc-stats">
            <span v-if="f.added > 0" class="fc-add">+{{ f.added }}</span>
            <span v-if="f.removed > 0" class="fc-del">-{{ f.removed }}</span>
          </span>
        </button>
        <template v-if="openPaths.has(f.path)">
          <pre v-if="f.diff" class="fc-diff">
            <div
              v-for="(line, i) in f.diff.split('\n')"
              :key="i"
              class="fc-diff-line"
              :class="diffClass(line)"
            >{{ line || ' ' }}</div>
            <div v-if="f.truncated" class="fc-diff-truncated">…(diff 过长,已截断)</div>
          </pre>
          <div v-else class="fc-diff-empty">(二进制文件,无法展示 diff)</div>
        </template>
      </div>
      <button
        v-if="hiddenCount > 0"
        class="fc-more"
        @click="allOpen = !allOpen"
        :title="allOpen ? `收起,只显示前 ${DEFAULT_VISIBLE} 个文件` : '展开其余文件'"
      >
        <span>{{ allOpen ? '收起' : `展开其余 ${hiddenCount} 个文件` }}</span>
        <span class="fc-chevron fc-more-chevron" :class="{ open: allOpen }">▸</span>
      </button>
    </div>
  </div>
</template>
