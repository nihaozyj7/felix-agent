import { getCurrentScope, onScopeDispose, ref, watch, type Ref } from 'vue';
import { getItem, setItem, flushUIStore } from '../utils/uiStore';

/**
 * 界面偏好持久化 composable(带写节流)。
 *
 * 底层走 utils/uiStore(后端 UI 状态存储,%AppData%\Felix\uistate\):不再依赖 WebView2
 * 的 localStorage(其数据目录按 exe 名隔离,改名/换 exe 会丢)。纯浏览器预览
 * (无 Go)时 uiStore 自动回退 localStorage,行为不变。
 *
 * 流式输出期间状态每帧都在变,若每次都序列化 + 写后端会频繁 Io;
 * 用 delay(默认 400ms)debounce,只在变化停顿后落盘一次。
 *
 * 注意是两层 debounce:本文件的 delay 决定「何时调 setItem」,uiStore 的 400ms
 * 决定「何时写后端」。关窗时若只冲刷 uiStore 的后端队列,还在本文件 timer 里的
 * 那次变更根本没进队列 → 丢最后一次(排队消息就有 800ms 的 delay)。
 * 因此这里注册了统一的 pagehide/beforeunload/scope-dispose 冲刷:先同步执行所有
 * 待写 timer,再冲刷 uiStore 的后端队列。
 */

/** 所有还没落盘的写入器(模块级,只注册一次关窗监听) */
const pendingWriters = new Set<() => void>();
let unloadHookInstalled = false;

/** 立即写完所有待写的键,再冲刷 uiStore 的后端写队列(关窗/卸载时调用) */
export function flushPendingWrites(): void {
  for (const write of Array.from(pendingWriters)) {
    try {
      write();
    } catch {
      /* 单个键失败不影响其它键 */
    }
  }
  flushUIStore();
}

/** 注册一次关窗冲刷(pagehide 覆盖关闭窗口/刷新/切后台,beforeunload 兜底) */
function installUnloadHook(): void {
  if (unloadHookInstalled) return;
  unloadHookInstalled = true;
  window.addEventListener('pagehide', flushPendingWrites);
  window.addEventListener('beforeunload', flushPendingWrites);
}

export function useLocalStorage<T>(
  key: string,
  initial: T | (() => T),
  delay = 400
): [Ref<T>, (v: T | ((prev: T) => T)) => void] {
  const value = ref<T>(readInitial()) as Ref<T>;

  function readInitial(): T {
    try {
      const raw = getItem(key);
      if (raw != null) return JSON.parse(raw) as T;
    } catch {
      /* ignore */
    }
    return typeof initial === 'function' ? (initial as () => T)() : initial;
  }

  let timer: number | undefined;
  /** 有尚未落盘的变更(delay 还没到) */
  let pending = false;

  /** 跳过 delay 立即写一次(没有待写内容时什么都不做) */
  const writeNow = (): void => {
    if (!pending) return;
    pending = false;
    if (timer !== undefined) {
      window.clearTimeout(timer);
      timer = undefined;
    }
    try {
      setItem(key, JSON.stringify(value.value));
    } catch {
      /* ignore */
    }
  };

  watch(value, () => {
    pending = true;
    window.clearTimeout(timer);
    timer = window.setTimeout(writeNow, delay);
  });

  pendingWriters.add(writeNow);
  installUnloadHook();
  /* 组件/作用域卸载也算一次「离开」:立即写完,别让最后一次变更困在 timer 里 */
  if (getCurrentScope()) {
    onScopeDispose(() => {
      writeNow();
      pendingWriters.delete(writeNow);
    });
  }

  const setValue = (v: T | ((prev: T) => T)) => {
    value.value = typeof v === 'function' ? (v as (p: T) => T)(value.value) : v;
  };

  return [value, setValue];
}
