<script setup lang="ts">
import { CloseIcon, LogoIcon, MaxIcon, MinIcon, MoonIcon, SettingsIcon, SunIcon } from './icons';

defineProps<{
  theme: 'dark' | 'light';
  onToggleTheme: () => void;
  onSettings: () => void;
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
  <header class="topbar">
    <div class="brand">
      <div class="brand-logo">
        <LogoIcon />
      </div>
      <span class="brand-name">NyaaChat</span>
      <span class="brand-tag">喵喵聊天</span>
    </div>
    <div class="topbar-spacer"></div>
    <button class="icon-btn" title="切换深浅主题" aria-label="切换深浅主题" @click="onToggleTheme">
      <MoonIcon v-if="theme === 'dark'" />
      <SunIcon v-else />
    </button>
    <button class="icon-btn" title="设置" aria-label="设置" @click="onSettings">
      <SettingsIcon />
    </button>
    <div style="width: 2px; height: 18px; background: var(--border); border-radius: 1px; margin: 0 4px"></div>
    <button class="icon-btn win-btn" aria-label="最小化" @click="minimize">
      <MinIcon />
    </button>
    <button class="icon-btn win-btn" aria-label="最大化" @click="toggleMaximize">
      <MaxIcon />
    </button>
    <button class="icon-btn win-btn win-close" aria-label="关闭" @click="close">
      <CloseIcon />
    </button>
  </header>
</template>
