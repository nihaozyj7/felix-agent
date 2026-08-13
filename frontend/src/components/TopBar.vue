<script setup lang="ts">
import { CloseIcon, LogoIcon, MaxIcon, MinIcon, MoonIcon, SearchIcon, SettingsIcon, SunIcon } from './icons';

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
      <div class="w-[26px] h-[26px] rounded bg-status text-white flex items-center justify-center">
        <LogoIcon />
      </div>
      <span class="text-[13px] font-semibold tracking-[0.01em]">NyaaChat</span>
      <span class="text-[11px] tracking-[0.02em] text-text-secondary px-1.5 py-0.5 border border-border rounded-full ml-0.5">喵喵聊天</span>
    </div>
    <div class="flex-1"></div>
    <button class="icon-btn" title="搜索对话" aria-label="搜索对话" @click="onSearch">
      <SearchIcon />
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
    <button
      class="icon-btn w-10 hover:bg-[rgba(255,0,0,0.8)] hover:text-white"
      aria-label="关闭"
      @click="close"
    >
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
</style>
