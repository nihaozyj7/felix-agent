import { onBeforeUnmount, onMounted, watch, type Ref } from 'vue';

// 只让最上层查看器响应按键，避免一次 Esc 关闭网页、代码和文本三层。
type Handler = (event: KeyboardEvent) => void;
const stack: Handler[] = [];
function dispatch(event: KeyboardEvent) {
  if (!event.isComposing) stack[stack.length - 1]?.(event);
}

export function useViewerKeys(handler: Handler, visible?: Ref<boolean>) {
  function remove() {
    const index = stack.indexOf(handler);
    if (index >= 0) stack.splice(index, 1);
    if (!stack.length) window.removeEventListener('keydown', dispatch, true);
  }
  function add() {
    if (!stack.length) window.addEventListener('keydown', dispatch, true);
    stack.push(handler);
  }
  if (visible) watch(visible, value => value ? add() : remove());
  else onMounted(add);
  onBeforeUnmount(remove);
}
