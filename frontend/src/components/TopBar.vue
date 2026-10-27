<script setup lang="ts">
import { CloseIcon, MaxIcon, MinIcon, MoonIcon, SearchIcon, SettingsIcon, SunIcon } from './icons';
import LogoMark from './LogoMark.vue';

defineProps<{
  theme: 'dark' | 'light';
  onToggleTheme: () => void;
  onSettings: () => void;
  onSearch: () => void;
}>();

/**
 * 窗口控制:Wails(WebView2)环境下调用 runtime;
 * 纯浏览器模式下为 no-op。
 * 注意:v2.13 runtime 无 WindowClose,退出应用用 Quit()。
 */
const minimize = () => window.runtime?.WindowMinimise();
const toggleMaximize = () => window.runtime?.WindowToggleMaximise();
const close = () => window.runtime?.Quit();
</script>

<template>
<header class="topbar-drag h-11 flex-none flex items-center gap-2.5 pl-2.5 pr-1.5 bg-sidebar border-b border-border">
  <div class="flex items-center gap-2 select-none">
    <!-- 品牌 logo:图片铺满 26px 圆角方块(圆角与外框由外层容器裁切) -->
    <div class="w-6.5 h-6.5 rounded overflow-hidden flex-none">
      <LogoMark />
    </div>
    <!-- 品牌字:艺术字。首字母 F 用衬线斜体大字号(视觉高度约等于左侧 26px 的 logo),
         其后 elix 小一号;整行用品牌色→前景色渐变填充,深浅主题自适应 -->
    <span class="brand-word select-none" role="img" aria-label="Felix">
      <span class="brand-f" aria-hidden="true">F</span><span class="brand-rest" aria-hidden="true">elix</span>
    </span>
  </div>
  <div class="flex-1"></div>
  <button class="icon-btn" title="搜索对话" aria-label="搜索对话" @click="onSearch">
    <SearchIcon class=" w-4.5 h-4.5" />
  </button>
  <button class="icon-btn" title="切换深浅主题" aria-label="切换深浅主题" @click="onToggleTheme">
    <MoonIcon v-if="theme === 'dark'" />
    <SunIcon v-else />
  </button>
  <button class="icon-btn" title="设置" aria-label="设置" @click="onSettings">
    <SettingsIcon />
  </button>
  <div style="width: 2px; height: 18px; background: var(--border); border-radius: 1px; margin: 0 4px"></div>
  <button class="icon-btn w-10 hover:bg-hover-overlay" aria-label="最小化" @click="minimize">
    <MinIcon />
  </button>
  <button class="icon-btn w-10 hover:bg-hover-overlay" aria-label="最大化" @click="toggleMaximize">
    <MaxIcon />
  </button>
  <button class="icon-btn w-10 hover:bg-[rgba(255,0,0,0.8)] hover:text-white" aria-label="关闭" @click="close">
    <CloseIcon />
  </button>
</header>
</template>

<style scoped>
/* Wails v2.13 frameless:整条顶栏作为窗口拖拽手柄,内部按钮/输入不可拖动 */
.topbar-drag {
  --wails-draggable: drag;
}
.topbar-drag :deep(button),
.topbar-drag :deep(input),
.topbar-drag :deep(select) {
  --wails-draggable: no-drag;
}

/* 品牌艺术字:衬线斜体 + 品牌色渐变填充 + 轻微光晕,双主题自适应。
 * 各子 span 必须各自挂渐变(background-clip: text 只裁切自身文字)。 */
.brand-word {
  display: inline-flex;
  align-items: baseline;
  line-height: 1;
  white-space: nowrap;
  font-family: "Georgia", "Cambria", "Times New Roman", "Songti SC", serif;
}
.brand-word > span {
  background-image: linear-gradient(135deg, var(--status) 0%, #74d4ff 52%, var(--text) 100%);
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
  color: transparent;
  font-style: italic;
}
/* 首字母 F:字高约 24px,与左侧 26px 的 logo 视觉齐平 */
.brand-f {
  font-size: 34px;
  font-weight: 800;
  letter-spacing: -0.03em;
  padding-right: 1px;
  text-shadow: 0 0 10px color-mix(in srgb, var(--status) 42%, transparent);
}
.brand-rest {
  font-size: 17px;
  font-weight: 700;
  letter-spacing: 0.02em;
  text-shadow: 0 0 8px color-mix(in srgb, var(--status) 24%, transparent);
}
</style>
