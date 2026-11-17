<script setup lang="ts">
import { StepChevronIcon } from './icons';

/** 步骤卡片通用壳:头部(图标+标题+单行摘要+meta+chevron)+可折叠内容区。
 * open 控制展开;头部点击切换(用户可手动展开/收起)。
 * compact = 紧凑时间线行(执行过程折叠块内):去掉单行摘要、缩小内边距与字号,降低视觉重量。
 * headless = 不渲染头部(思考中的实时卡片):那行「思考过程 · 思考中…」与工具条尾部的执行态重复,
 *   正文自己就能说明这是思考内容,于是整行去掉、正文直接作为卡片主体。 */
defineProps<{
  className?: string;
  open: boolean;
  onToggle: () => void;
  compact?: boolean;
  /** 不可展开(仅摘要模式):隐藏 chevron 且点击无效 */
  noToggle?: boolean;
  /** 无头部(思考中的实时卡片):不渲染标题行,正文直接作为卡片主体 */
  headless?: boolean;
}>();
</script>

<template>
  <div class="step" :class="[className, { open, compact, headless }]">
    <button v-if="!headless" class="step-head" :aria-expanded="open" @click="onToggle">
      <span v-if="$slots.icon" class="step-icon"><slot name="icon" /></span>
      <span class="step-label"><slot name="label" /></span>
      <span v-if="!compact && $slots.preview" class="step-preview"><slot name="preview" /></span>
      <span v-if="$slots.meta" class="step-meta"><slot name="meta" /></span>
      <StepChevronIcon v-if="!noToggle" class="step-chevron" />
    </button>
    <div class="step-body">
      <div class="step-inner">
        <div class="step-content"><slot /></div>
      </div>
    </div>
  </div>
</template>
