import { useState, useEffect } from 'react';

/**
 * localStorage 持久化 hook(带写节流)。
 * 流式输出期间 state 每帧都在变,若每次都 JSON.stringify + setItem,
 * 会持续卡 WebView 主线程;用 delay(默认 400ms)debounce,只在变化
 * 停顿后落盘一次。
 */
export function useLocalStorage<T>(key: string, initial: T | (() => T), delay = 400) {
  const [value, setValue] = useState<T>(() => {
    try {
      const raw = window.localStorage.getItem(key);
      if (raw != null) return JSON.parse(raw) as T;
    } catch {
      /* ignore */
    }
    return typeof initial === 'function' ? (initial as () => T)() : initial;
  });

  useEffect(() => {
    const id = window.setTimeout(() => {
      try {
        window.localStorage.setItem(key, JSON.stringify(value));
      } catch {
        /* ignore */
      }
    }, delay);
    return () => window.clearTimeout(id);
  }, [key, value, delay]);

  return [value, setValue] as const;
}
