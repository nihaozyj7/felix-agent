<script setup lang="ts">
/* 输入框候选浮层(输入区 `/` 指令与 `@` 文件引用共用)。
 *
 * 只负责展示与点击:过滤、键盘上下选择、选中后往输入框里写什么,全在 Composer 里。
 * 类型 HintItem 与 WorkspaceFileList 同处 types.ts(组件文件不放导出类型)。
 */

import type { HintItem } from '../types';

const props = defineProps<{
  items: HintItem[];
  /** 当前高亮项(键盘上下移动) */
  activeIndex: number;
  /** 一条候选都没有时显示的说明 */
  emptyText: string;
  /** 卡片右下角的操作提示 */
  hint?: string;
}>();

const emit = defineEmits<{
  (e: 'pick', index: number): void;
  (e: 'hover', index: number): void;
}>();
</script>

<template>
  <div class="composer-hints" role="listbox">
    <div v-if="props.items.length === 0" class="composer-hints-empty">{{ props.emptyText }}</div>
    <template v-else>
      <button
        v-for="(it, i) in props.items"
        :key="it.key"
        class="composer-hint"
        :class="{ 'composer-hint-active': i === props.activeIndex }"
        role="option"
        :aria-selected="i === props.activeIndex"
        :title="it.label"
        @mouseenter="emit('hover', i)"
        @mousedown.prevent
        @click="emit('pick', i)"
      >
        <span class="composer-hint-mark" :class="{ 'composer-hint-mark-dir': it.isDir }">{{ it.mark }}</span>
        <span class="composer-hint-text">
          <span class="composer-hint-label">{{ it.label }}</span>
          <span v-if="it.desc" class="composer-hint-desc">{{ it.desc }}</span>
        </span>
      </button>
      <div v-if="props.hint" class="composer-hints-foot">{{ props.hint }}</div>
    </template>
  </div>
</template>
