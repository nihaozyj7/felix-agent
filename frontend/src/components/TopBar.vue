<script setup lang="ts">
import { ref } from 'vue';
import { BotIcon, CloseIcon, MaxIcon, MinIcon, MoonIcon, SearchIcon, SettingsIcon, SunIcon } from './icons';
import LogoMark from './LogoMark.vue';

defineProps<{
  theme: 'dark' | 'light';
  /** 当前对话的工作区名(临时对话显示「临时对话」),跟在品牌字后面一起展示 */
  workspace?: string;
  /** 协同 agent 数量(运行中 + 待命;0 时按钮仍显示,点开是说明) */
  collabCount?: number;
  /** 协同面板是否展开(TopBar 只是触发器,面板由 App 渲染在按钮下方) */
  collabOpen?: boolean;
  onToggleTheme: () => void;
  onSettings: () => void;
  onSearch: () => void;
  /** 点协同按钮:把按钮元素交给 App 作为面板定位锚点 */
  onCollab?: (el: HTMLElement) => void;
}>();

/** 协同按钮元素:面板位置以它的矩形为基准 */
const collabBtnEl = ref<HTMLElement | null>(null);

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
<!-- 标题栏不画下分割线:与左侧栏、会话面板连成一片,层次交给背景色差 -->
<header class="topbar-drag h-[42px] flex-none flex items-center gap-2.5 pl-[10px] pr-1.5 bg-sidebar">
  <div class="flex items-center gap-2 select-none min-w-0">
    <!-- 品牌 logo:图片铺满 26px 圆角方块(圆角与外框由外层容器裁切) -->
    <div class="w-6.5 h-6.5 rounded-ctrl logo-box overflow-hidden flex-none">
      <LogoMark />
    </div>
    <!-- 品牌字:全小写的终端单词「felix」——等宽字体、非斜体,末尾跟一个闪烁光标 -->
    <span class="brand-word select-none flex-none" role="img" aria-label="felix">
      <span class="brand-text" aria-hidden="true">felix</span>
    </span>
    <!-- 当前对话所属工作区:临时对话 → 「临时对话」,用户打开的文件夹 → 文件夹名。
         字号/字重刻意弱于品牌字,只作定位信息;过长时截断(完整值在 title 里) -->
    <span
      v-if="workspace"
      class="flex-none max-w-[38vw] truncate text-[13px] leading-none text-text-secondary select-none"
      :title="`当前工作区:${workspace}`"
    >
      <span class="opacity-55">-</span> {{ workspace }}
    </span>
  </div>
  <div class="flex-1"></div>
  <!-- 协同 agent:派出去独立跑的后台对话。按钮常驻(数量为 0 时也能打开看说明),
       有 agent 时右上角带数量徽标;点开的面板挂在按钮下方(useViewportPanel 钳制位置) -->
  <button
    ref="collabBtnEl"
    class="icon-btn relative"
    :class="collabCount ? 'text-text' : ''"
    :title="collabCount ? `协同 agent:${collabCount} 个` : '协同 agent'"
    aria-label="协同 agent"
    :aria-expanded="collabOpen"
    @click="onCollab?.(collabBtnEl as HTMLElement)"
  >
    <BotIcon />
    <span v-if="collabCount" class="collab-badge">{{ collabCount > 9 ? '9+' : collabCount }}</span>
  </button>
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
  <div style="width: 2px; height: 18px; background: var(--border); border-radius: 999px"></div>
  <!-- 窗口控制:与左侧搜索/主题/设置按钮完全一致(复用 .icon-btn = 32×32 正方形、4px 圆角、
       同一 hover 底色),不额外指定尺寸;关闭按钮只换成红色 hover -->
  <button class="icon-btn" aria-label="最小化" @click="minimize">
    <MinIcon />
  </button>
  <button class="icon-btn" aria-label="最大化" @click="toggleMaximize">
    <MaxIcon />
  </button>
  <button class="icon-btn hover:bg-[rgba(255,0,0,0.8)] hover:text-white" aria-label="关闭" @click="close">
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

/* 协同按钮上的数量徽标:压在图标右上角,不占布局(数量变化不推动其它按钮) */
.collab-badge {
  position: absolute;
  top: 1px;
  right: 1px;
  min-width: 13px;
  height: 13px;
  padding: 0 3px;
  border-radius: 999px;
  background: var(--status);
  color: #fff;
  font-size: 9px;
  line-height: 13px;
  text-align: center;
  font-variant-numeric: tabular-nums;
  pointer-events: none;
}

/* 品牌字:终端单词「felix」——等宽字体、全小写、非斜体,
 * 文字沿用品牌色→前景色渐变填充。 */.brand-word {
  display: inline-flex;
  align-items: center;
  line-height: 1;
  white-space: nowrap;
  font-family: ui-monospace, "Cascadia Mono", "SFMono-Regular", Menlo, Consolas, "Liberation Mono", monospace;
  font-size: 18px;
  font-weight: 600;
  font-style: normal;
  letter-spacing: 0.01em;
}
.brand-text {
  background-image: linear-gradient(135deg, var(--status) 0%, #74d4ff 52%, var(--text) 100%);
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
  color: transparent;
  text-shadow: 0 0 10px color-mix(in srgb, var(--status) 30%, transparent);
}
</style>
