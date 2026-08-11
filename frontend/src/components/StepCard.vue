<script setup lang="ts">
import { StepChevronIcon } from './icons';

/** 步骤卡片通用壳:头部(图标+标题+单行摘要+meta+chevron)+可折叠内容区。
 * open 控制展开;头部点击切换(用户可手动展开/收起)。 */
defineProps<{
  className?: string;
  open: boolean;
  onToggle: () => void;
}>();
</script>

<template>
  <div class="step" :class="[className, { open }]">
    <button class="step-head" :aria-expanded="open" @click="onToggle">
      <span v-if="$slots.icon" class="step-icon"><slot name="icon" /></span>
      <span class="step-label"><slot name="label" /></span>
      <span v-if="$slots.preview" class="step-preview"><slot name="preview" /></span>
      <span v-if="$slots.meta" class="step-meta"><slot name="meta" /></span>
      <StepChevronIcon class="step-chevron" />
    </button>
    <div class="step-body">
      <div class="step-inner">
        <div class="step-content"><slot /></div>
      </div>
    </div>
  </div>
</template>
