import { ref, watch, type Ref } from 'vue';

/**
 * localStorage 持久化 composable(带写节流)。
 * 流式输出期间状态每帧都在变,若每次都 JSON.stringify + setItem,
 * 会持续卡 WebView 主线程;用 delay(默认 400ms)debounce,只在变化
 * 停顿后落盘一次。
 */
export function useLocalStorage<T>(
  key: string,
  initial: T | (() => T),
  delay = 400
): [Ref<T>, (v: T | ((prev: T) => T)) => void] {
  const value = ref<T>(readInitial()) as Ref<T>;

  function readInitial(): T {
    try {
      const raw = window.localStorage.getItem(key);
      if (raw != null) return JSON.parse(raw) as T;
    } catch {
      /* ignore */
    }
    return typeof initial === 'function' ? (initial as () => T)() : initial;
  }

  let timer: number | undefined;
  watch(value, () => {
    window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      try {
        window.localStorage.setItem(key, JSON.stringify(value.value));
      } catch {
        /* ignore */
      }
    }, delay);
  });

  const setValue = (v: T | ((prev: T) => T)) => {
    value.value = typeof v === 'function' ? (v as (p: T) => T)(value.value) : v;
  };

  return [value, setValue];
}
