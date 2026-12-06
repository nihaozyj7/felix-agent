import type { Directive } from 'vue';

/**
 * v-dismiss:遮罩「单击」才关闭——按下与抬起都落在遮罩自身上才算一次单击。
 *
 * 为什么不用 `@click`:click 的 target 是「按下点」与「抬起点」的公共祖先。用户在弹层里
 * 按下鼠标(拖选文本、拖选一段内容)再把鼠标拖到遮罩上松开时,公共祖先正是遮罩,
 * `@click` 于是被触发,弹层被误关。这里 pointerdown 时记下「按下的目标是不是遮罩本身」,
 * pointerup 时两个条件同时成立才执行关闭。
 *
 * 用法:遮罩元素上 `v-dismiss="关闭函数"`,替代原来的 `@click="关闭函数"`。
 * 值是函数,不是立即执行的语句;内联写法要包成箭头函数:`v-dismiss="() => (open = false)"`。
 * 弹层内容不需要再写 `@click.stop`;遮罩嵌套时(staging 弹窗叠在设置弹窗上)内层遮罩的
 * 按下/抬起 target 是内层元素而非外层遮罩自身,不会误关外层。
 */
const pressed = new WeakSet<HTMLElement>();
const listeners = new WeakMap<HTMLElement, { down: EventListener; up: EventListener }>();
/* 回调单独存:指令值每次渲染都是新的内联箭头函数,updated 里只换回调,不重挂监听 */
const callbacks = new WeakMap<HTMLElement, () => void>();

export const vDismiss: Directive<HTMLElement, () => void> = {
  mounted(el, binding) {
    callbacks.set(el, binding.value);
    const down: EventListener = (ev) => {
      const e = ev as PointerEvent;
      if (e.target === e.currentTarget) pressed.add(el);
      else pressed.delete(el);
    };
    const up: EventListener = (ev) => {
      const e = ev as PointerEvent;
      const hit = pressed.has(el) && e.target === e.currentTarget;
      pressed.delete(el);
      if (hit) callbacks.get(el)?.();
    };
    el.addEventListener('pointerdown', down);
    el.addEventListener('pointerup', up);
    listeners.set(el, { down, up });
  },
  updated(el, binding) {
    callbacks.set(el, binding.value);
  },
  unmounted(el) {
    const l = listeners.get(el);
    if (l) {
      el.removeEventListener('pointerdown', l.down);
      el.removeEventListener('pointerup', l.up);
    }
    listeners.delete(el);
    callbacks.delete(el);
    pressed.delete(el);
  },
};
