<script setup lang="ts">
/**
 * 三球波浪加载指示:三个小球依次上下跳动(最常见的 loading 动画)。
 *
 * 只负责图形本身,文案由调用方在外侧渲染——本项目里统一是「文案 + 三球」的排列
 * (如「等待响应 ●●●」「思考中 ●●●」),三球跟在文案后面而不是当前缀。
 * 小球尺寸用 em,跟随调用处的 font-size 自适应;颜色固定取状态色,与旧的单点呼吸(.wait-dot)同源。
 */
</script>

<template>
  <span class="wave-dots" aria-hidden="true">
    <span class="wave-dot" />
    <span class="wave-dot" />
    <span class="wave-dot" />
  </span>
</template>
