<script setup lang="ts">
/** 消息操作按钮(点击不冒泡,避免触发消息卡片/头部事件)。
 *  图标 + 可选短标签:只给图标时用户不容易看出作用,传 label 显示一两字说明;
 *  完整说明仍由 title 悬浮提示给出,两侧不重复长文案。 */
defineProps<{
  title: string;
  danger?: boolean;
  /** 可见短标签(如「复制」);不传则退化为纯图标按钮 */
  label?: string;
  onClick: () => void;
}>();
</script>

<template>
  <button
    class="flex-none h-[22px] rounded flex items-center justify-center text-text-secondary transition-colors hover:bg-hover-overlay hover:text-text"
    :class="[
      label ? 'px-1 gap-0.5 text-[10.5px] tracking-[0.02em] whitespace-nowrap' : 'w-[22px]',
      danger ? 'hover:bg-[rgba(255,0,0,0.12)] hover:text-error' : '',
    ]"
    :title="title"
    :aria-label="title"
    @click.stop="onClick"
  >
    <slot />
    <span v-if="label">{{ label }}</span>
  </button>
</template>
