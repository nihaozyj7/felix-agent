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
      /* leading-none:把文字行盒高度压到等于字号,否则行盒被祖先 line-height(1.4~1.75)撑高,
       * flex 居中的是行盒而非字形,中文小字会明显低于 13px 图标,看起来「没对齐」 */
      label ? 'px-1 gap-1 text-[10.5px] leading-none tracking-[0.02em] whitespace-nowrap' : 'w-[22px]',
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
