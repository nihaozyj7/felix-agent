/**
 * 历史栏对话右键菜单的**单例**状态。
 *
 * 为什么不能每个对话项各自维护一份「我的菜单开没开」:菜单是 Teleport 到 body 的
 * `<div class="conv-menu">`,各开各的就会在右键另一项时同时挂着两份——被右键那一项
 * 用 `@contextmenu.stop` 挡住了冒泡,旧菜单那份「点别处关闭」的 window 监听收不到,
 * 于是多个菜单叠在一起、点不掉,再右键又像「闪一下打不开」。改为全局只有一份目标:
 * 任何一项右键都直接覆盖它(旧菜单随那一项的渲染自动卸载),同一时刻只可能有一份菜单。
 *
 * 关闭监听也只在这里绑一次(以前是每个对话项各绑 4 个 window 监听,列表一长就是几百个
 * 监听器,而且互相看不到对方的状态)。
 */
import { ref } from 'vue';

export type ConvMenuTarget = {
  /** 打开菜单的对话 id(菜单由该项的 Teleport 渲染) */
  id: string;
  /** 视口坐标(contextmenu 的 clientX / clientY) */
  x: number;
  y: number;
};

/** 当前打开的菜单;null = 没有菜单 */
export const convMenuTarget = ref<ConvMenuTarget | null>(null);

/** 菜单自身的 class:落在它里面的按下/点击/右键都不算「点别处」 */
const MENU_SEL = '.conv-menu';
const inMenu = (e: Event) => {
  const t = e.target as HTMLElement | null;
  return !!t && typeof t.closest === 'function' && !!t.closest(MENU_SEL);
};

const onPointerDown = (e: PointerEvent) => {
  if (convMenuTarget.value && !inMenu(e)) closeConvMenu();
};
const onClick = (e: MouseEvent) => {
  if (convMenuTarget.value && !inMenu(e)) closeConvMenu();
};
const onContextMenu = (e: MouseEvent) => {
  if (convMenuTarget.value && !inMenu(e)) closeConvMenu();
};
const onKeydown = (e: KeyboardEvent) => {
  if (e.key === 'Escape' && convMenuTarget.value) closeConvMenu();
};
/** 滚动(含内部滚动容器,scroll 不冒泡,必须用捕获阶段)、窗口失焦都关闭,避免菜单与列表脱节 */
const onScroll = () => closeConvMenu();

let bound = false;
/** 首次打开菜单时才绑监听(没点过右键不产生常驻开销) */
const bindOnce = () => {
  if (bound) return;
  bound = true;
  /* 三个指针类事件都走捕获阶段:**先关旧菜单、再让被点的那一项打开新菜单**。
   * 放冒泡阶段会反过来(旧菜单还没关、新菜单已开),观感就是闪一下 + 叠在一起。 */
  window.addEventListener('pointerdown', onPointerDown, true);
  window.addEventListener('click', onClick, true);
  window.addEventListener('contextmenu', onContextMenu, true);
  window.addEventListener('keydown', onKeydown, true);
  window.addEventListener('scroll', onScroll, true);
  window.addEventListener('blur', onScroll);
};

export const openConvMenu = (id: string, x: number, y: number) => {
  bindOnce();
  convMenuTarget.value = { id, x, y };
};

export const closeConvMenu = () => {
  if (convMenuTarget.value) convMenuTarget.value = null;
};
