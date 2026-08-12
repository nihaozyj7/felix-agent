<script setup lang="ts">
/** 消息操作按钮(点击不冒泡,避免触发消息卡片/头部事件) */
defineProps<{
  title: string;
  danger?: boolean;
  onClick: () => void;
}>();
</script>

<template>
  <button
    class="w-[22px] h-[22px] rounded flex items-center justify-center text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
    :class="danger ? 'hover:bg-[rgba(255,0,0,0.12)] hover:text-error' : ''"
    :title="title"
    :aria-label="title"
    @click.stop="onClick"
  >
    <slot />
  </button>
</template>
