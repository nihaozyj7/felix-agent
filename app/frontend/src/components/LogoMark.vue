<script setup lang="ts">
import logoUrl from '../assets/logo.png';

/**
 * 品牌 logo(位图)。
 *
 * 原先用的是 icons.ts 里手绘的矢量小蜜蜂(LogoIcon),现已换成用户提供的 logo 图片。
 * 组件自身铺满外层容器(object-cover 裁切),尺寸与圆角交给调用方的 class:
 * 顶栏是 26px 圆角方块、气泡头像用 rounded-full 裁成圆形、空状态是 52px 圆角方块。
 */
defineProps<{
  /** 无障碍替代文本(默认「Felix」) */
  alt?: string;
}>();
</script>

<template>
  <img :src="logoUrl" :alt="alt ?? 'Felix'" class="logo-mark" draggable="false" />
</template>

<style scoped>
.logo-mark {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  user-select: none;
  -webkit-user-drag: none;
}
</style>
