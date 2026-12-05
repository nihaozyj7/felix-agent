<script setup lang="ts">
/**
 * 内容字体选择器(替代原生 <select>)。
 *
 * 原生 select 的弹出列表宽度取「最宽选项」,而系统字体列表里存在很长的字体族名
 * (如 "Cambria & Cambria Math"),在 WebView2 里会把下拉面板撑到接近整屏宽度,
 * 远超设置窗口。这里改成自绘面板:固定 240px 宽、限高滚动、支持搜索过滤,
 * 选项用字体自身渲染自身名字做预览。
 *
 * 面板挂在 body 下(复用 Portal):设置面板内部有滚动容器,absolute 定位会被裁剪,
 * 也会随滚动脱节;fixed 定位后按按钮实际位置贴边内收。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import Portal from './Portal.vue';

const props = defineProps<{
  /** 当前字体名;'system' 或空表示跟随系统 */
  modelValue: string;
  /** 系统已安装字体(可为空,此时只有「系统默认」) */
  fonts: string[];
  /** 控件宽度(px),与设置面板其它输入框保持一致 */
  width?: number;
}>();

const emit = defineEmits<{ 'update:modelValue': [value: string] }>();

/** 面板宽度与最大高度(px) */
const PANEL_W = 240;
const PANEL_MAX_H = 260;
/** 面板与按钮、视口边缘的最小间距(px) */
const GAP = 4;
const EDGE_GAP = 6;

const open = ref(false);
const query = ref('');
const btnRef = ref<HTMLButtonElement | null>(null);
const panelRef = ref<HTMLElement | null>(null);
const searchRef = ref<HTMLInputElement | null>(null);
const left = ref(0);
const top = ref(0);
const placed = ref(false);

/** 全部可选项:跟随系统 + 系统已装字体 + 当前值(若列表里还没有) */
const allOptions = computed(() => {
  const opts = ['system', ...props.fonts];
  const cur = props.modelValue;
  if (cur && cur !== 'system' && !props.fonts.includes(cur)) opts.splice(1, 0, cur);
  return opts;
});

/** 搜索过滤(字体名大小写不敏感;「系统默认」始终保留) */
const visibleOptions = computed(() => {
  const q = query.value.trim().toLowerCase();
  if (!q) return allOptions.value;
  return allOptions.value.filter((f) => f === 'system' || f.toLowerCase().includes(q));
});

const label = (f: string) => (f === 'system' ? '系统默认' : f);

/** 选项自身的 font-family(预览用);'system' 保持界面默认字体 */
const itemFont = (f: string) => (f === 'system' ? '' : `'${f.replace(/"/g, '\\"')}'`);

/** 仅在值变化时重建面板位置:先按按钮下方落位,量出尺寸后再收进视口 */
const place = async () => {
  placed.value = false;
  const btn = btnRef.value;
  if (!btn) return;
  const r = btn.getBoundingClientRect();
  // 水平:优先右对齐到按钮右边缘(控件在设置行右侧),左侧放不下时改为左对齐
  const desiredLeft = r.right - PANEL_W;
  left.value = Math.min(
    Math.max(desiredLeft, EDGE_GAP),
    Math.max(EDGE_GAP, window.innerWidth - PANEL_W - EDGE_GAP),
  );
  const below = window.innerHeight - r.bottom - GAP - EDGE_GAP;
  const above = r.top - GAP - EDGE_GAP;
  const h = panelRef.value?.offsetHeight ?? PANEL_MAX_H;
  // 下方放不下、上方更宽裕时向上展开
  top.value = below < Math.min(h, PANEL_MAX_H) && above > below ? r.top - GAP - h : r.bottom + GAP;
  placed.value = true;
};

/** 打开面板:定位 + 聚焦搜索框 + 当前项滚到可见处 */
const openPanel = async () => {
  query.value = '';
  open.value = true;
  await nextTick();
  void place();
  searchRef.value?.focus({ preventScroll: true });
  await nextTick();
  const sel = panelRef.value?.querySelector<HTMLElement>('.fp-item.on');
  sel?.scrollIntoView({ block: 'nearest' });
};

const closePanel = () => {
  open.value = false;
  query.value = '';
  placed.value = false;
};

/** 选中:回写给父组件(设置面板的 set() 立即落草稿) */
const pick = (f: string) => {
  closePanel();
  if (f !== props.modelValue) emit('update:modelValue', f);
};

/** 窗口滚动/缩放/失焦:关面板(面板内自身的滚动不算,否则列表滚不动) */
const onWindowScroll = (ev: Event) => {
  const t = ev.target as Node | null;
  if (t && panelRef.value?.contains(t)) return;
  closePanel();
};
const onViewportChange = () => closePanel();
const onKeydown = (ev: KeyboardEvent) => {
  if (ev.key !== 'Escape') return;
  ev.preventDefault();
  ev.stopPropagation();
  closePanel();
};

const bind = () => {
  window.addEventListener('keydown', onKeydown, true);
  window.addEventListener('scroll', onWindowScroll, true);
  window.addEventListener('resize', onViewportChange);
  window.addEventListener('blur', onViewportChange);
};
const unbind = () => {
  window.removeEventListener('keydown', onKeydown, true);
  window.removeEventListener('scroll', onWindowScroll, true);
  window.removeEventListener('resize', onViewportChange);
  window.removeEventListener('blur', onViewportChange);
};

watch(open, (v) => (v ? bind() : unbind()));
onBeforeUnmount(unbind);
</script>

<template>
  <div class="fp-wrap" :style="{ width: `${width ?? 160}px` }">
    <button
      ref="btnRef"
      type="button"
      class="qs-input fp-btn"
      aria-haspopup="listbox"
      :aria-expanded="open"
      aria-label="内容字体"
      @click="open ? closePanel() : openPanel()"
    >
      <span class="fp-value" :style="{ fontFamily: itemFont(modelValue) }">{{ label(modelValue) }}</span>
      <svg
        class="fp-arrow"
        :class="{ open }"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.8"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path d="m6 9 6 6 6-6" />
      </svg>
    </button>
    <Portal v-if="open">
      <!-- 透明遮罩:点击面板外任意位置只关闭面板 -->
      <div class="fp-mask" @mousedown="closePanel"></div>
      <div
        ref="panelRef"
        class="fp-panel"
        :style="{
          left: `${left}px`,
          top: `${top}px`,
          width: `${PANEL_W}px`,
          maxHeight: `${PANEL_MAX_H}px`,
          visibility: placed ? 'visible' : 'hidden',
        }"
        role="listbox"
      >
        <input
          ref="searchRef"
          v-model="query"
          class="fp-search"
          placeholder="搜索字体"
          spellcheck="false"
          @keydown.enter.prevent="visibleOptions.length && pick(visibleOptions[0])"
        />
        <div class="fp-list">
          <button
            v-for="f in visibleOptions"
            :key="f"
            type="button"
            class="fp-item"
            :class="{ on: f === modelValue }"
            :style="{ fontFamily: itemFont(f) }"
            role="option"
            :aria-selected="f === modelValue"
            :title="label(f)"
            @mousedown.prevent
            @click="pick(f)"
          >
            {{ label(f) }}
          </button>
          <div v-if="!visibleOptions.length" class="fp-tip">没有匹配的字体</div>
        </div>
      </div>
    </Portal>
  </div>
</template>

<style scoped>
/* 触发按钮:外观与设置面板其它输入框一致(qs-input 提供底色/描边/圆角) */
.fp-wrap {
  position: relative;
  flex: none;
}
.fp-btn {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  text-align: left;
  cursor: pointer;
}
.fp-value {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fp-arrow {
  flex: none;
  width: 12px;
  height: 12px;
  color: var(--text-secondary);
  transition: transform 0.15s;
}
.fp-arrow.open {
  transform: rotate(180deg);
}

/* 面板:fixed 定位到按钮旁,内部限高滚动 */
.fp-mask {
  position: fixed;
  inset: 0;
  z-index: 92;
}
.fp-panel {
  position: fixed;
  z-index: 93;
  display: flex;
  flex-direction: column;
  padding: 4px;
  border: 1px solid var(--border);
  border-radius: var(--card-radius);
  background: var(--bg);
  box-shadow: 0 8px 28px rgba(0, 0, 0, 0.35);
}
.fp-search {
  flex: none;
  margin: 0 0 4px;
  padding: 3px 6px;
  border: 1px solid var(--border);
  border-radius: var(--ctrl-radius);
  background: var(--sidebar);
  color: var(--text);
  font-size: 12px;
  outline: none;
}
.fp-search:focus {
  border-color: var(--active-border);
}
.fp-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.fp-item {
  flex: none;
  width: 100%;
  padding: 3px 6px;
  border: none;
  border-radius: var(--ctrl-radius);
  background: transparent;
  color: var(--text);
  font-size: 12.5px;
  line-height: 1.5;
  text-align: left;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  cursor: pointer;
}
.fp-item:hover {
  background: var(--hover-overlay);
}
.fp-item.on {
  color: var(--status);
  background: var(--active-bg);
}
.fp-tip {
  padding: 8px 6px;
  color: var(--text-secondary);
  font-size: 12px;
}
</style>
