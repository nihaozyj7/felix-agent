import { ref, watch, type Ref } from 'vue';
import { getItem, setItem } from '../utils/uiStore';

/**
 * 界面偏好持久化 composable(带写节流)。
 *
 * 底层走 utils/uiStore(后端 UI 状态存储,%AppData%\Felix\uistate\):不再依赖 WebView2
 * 的 localStorage(其数据目录按 exe 名隔离,改名/换 exe 会丢)。纯浏览器预览
 * (无 Go)时 uiStore 自动回退 localStorage,行为不变。
 *
 * 流式输出期间状态每帧都在变,若每次都序列化 + 写后端会频繁 Io;
 * 用 delay(默认 400ms)debounce,只在变化停顿后落盘一次。
 */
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
  watch(value, () => {
    window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      try {
        setItem(key, JSON.stringify(value.value));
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
