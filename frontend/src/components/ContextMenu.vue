<script setup lang="ts">
/**
 * 通用右键菜单(对话区域共用:输入区剪切/复制/粘贴、消息气泡操作项)。
 *
 * 由调用方给出屏幕坐标与菜单项列表,渲染到 body 下(复用 Portal,避免消息虚拟滚动的
 * content-visibility 让 fixed 定位失效)。菜单先按原始坐标渲染、量出尺寸后再贴边内收,
 * 所以贴近窗口右下角弹出时也不会被裁掉。
 *
 * 关闭时机:Esc、点击菜单外(全屏透明遮罩)、窗口滚动/缩放/失焦——后三者是防止
 * 「菜单飘在原地而参照物已经滚走」。
 */
import { nextTick, onBeforeUnmount, ref, watch } from 'vue';
import type { ContextMenuItem } from '../types';
import Portal from './Portal.vue';

const props = defineProps<{
  open: boolean;
  /** 弹出位置(视口坐标,一般取 contextmenu 事件的 clientX/clientY) */
  x: number;
  y: number;
  items: ContextMenuItem[];
}>();

const emit = defineEmits<{ close: [] }>();

/** 菜单距视口边缘的最小留白 */
const EDGE_GAP = 6;

const menuRef = ref<HTMLElement | null>(null);
const left = ref(0);
const top = ref(0);
/** 位置量好之前先隐藏,避免菜单在旧坐标上闪一帧 */
const placed = ref(false);

/** 先落在原始坐标,再按实际尺寸把菜单收进视口 */
const place = async () => {
  placed.value = false;
  left.value = props.x;
  top.value = props.y;
  await nextTick();
  const el = menuRef.value;
  if (!el) return;
  const w = el.offsetWidth;
  const h = el.offsetHeight;
  const maxLeft = Math.max(EDGE_GAP, window.innerWidth - w - EDGE_GAP);
  const maxTop = Math.max(EDGE_GAP, window.innerHeight - h - EDGE_GAP);
  left.value = Math.min(Math.max(props.x, EDGE_GAP), maxLeft);
  top.value = Math.min(Math.max(props.y, EDGE_GAP), maxTop);
  placed.value = true;
  // 让菜单容器拿到焦点:键盘方向键/Tab 与 Esc 都从菜单自身开始处理
  el.focus({ preventScroll: true });
};

const close = () => emit('close');

/** 选中一项:先关菜单再执行,后面的弹窗/预览不会与菜单重叠 */
const select = (item: ContextMenuItem) => {
  if (item.disabled) return;
  close();
  item.onSelect();
};

const onKeydown = (ev: KeyboardEvent) => {
  if (ev.key === 'Escape') {
    ev.preventDefault();
    ev.stopPropagation();
    close();
  }
};

/** 窗口滚动(含内部滚动容器)、缩放、失焦都关闭,避免菜单与参照物脱节 */
const onViewportChange = () => close();

const bindWindow = () => {
  window.addEventListener('keydown', onKeydown, true);
  window.addEventListener('scroll', onViewportChange, true);
  window.addEventListener('resize', onViewportChange);
  window.addEventListener('blur', onViewportChange);
};

const unbindWindow = () => {
  window.removeEventListener('keydown', onKeydown, true);
  window.removeEventListener('scroll', onViewportChange, true);
  window.removeEventListener('resize', onViewportChange);
  window.removeEventListener('blur', onViewportChange);
};

watch(
  () => props.open,
  (open) => {
    if (open) {
      bindWindow();
      void place();
    } else {
      unbindWindow();
      placed.value = false;
    }
  },
  { immediate: true },
);

onBeforeUnmount(unbindWindow);
</script>

<template>
  <Portal v-if="open">
    <!-- 透明遮罩:捕获菜单外的点击(右键菜单打开时点任何地方都只关闭菜单) -->
    <div class="fixed inset-0 z-[94]" @mousedown="close" @contextmenu.prevent="close"></div>
    <div
      ref="menuRef"
      class="fixed z-[95] min-w-[132px] py-1 rounded-md bg-bg border border-border shadow-[0_8px_28px_rgba(0,0,0,0.35)] outline-none select-none"
      :style="{ left: `${left}px`, top: `${top}px`, visibility: placed ? 'visible' : 'hidden' }"
      role="menu"
      tabindex="-1"
      @mousedown.stop
      @contextmenu.prevent
    >
      <button
        v-for="item in items"
        :key="item.key"
        class="ctx-item w-full flex items-center gap-2 px-2.5 py-1 text-[12px] text-left text-text transition-colors"
        :class="[
          item.danger ? 'ctx-item-danger' : '',
          item.disabled ? 'ctx-item-disabled' : 'hover:bg-hover-overlay',
        ]"
        :disabled="item.disabled"
        role="menuitem"
        @click="select(item)"
      >
        {{ item.label }}
      </button>
    </div>
  </Portal>
</template>

<style scoped>
/* 危险项与禁用项的配色跟随主题变量(深/浅主题共用一套逻辑) */
.ctx-item-danger:not(.ctx-item-disabled) {
  color: var(--error);
}

.ctx-item-danger:not(.ctx-item-disabled):hover {
  background: var(--hover-overlay);
}

.ctx-item-disabled {
  color: var(--text-secondary);
  opacity: 0.55;
  cursor: default;
}
</style>
