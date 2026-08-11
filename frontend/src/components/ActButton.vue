<script setup lang="ts">
/** 消息操作按钮(点击不冒泡,避免触发消息卡片/头部事件) */
defineProps<{
  title: string;
  danger?: boolean;
  onClick: () => void;
}>();
</script>

<template>
  <button class="msg-act" :class="{ danger }" :title="title" :aria-label="title" @click.stop="onClick">
    <slot />
  </button>
</template>
