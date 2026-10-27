import { getItem, setItem } from './uiStore';

/**
 * 主题镜像(wrc-theme)
 *
 * 真实主题存在后端设置(settings.json)里,UI 状态存储中的这一份是「启动兜底」:
 * 首帧渲染时设置还没从 Go 读回来,先用上次的主题避免深/浅色闪烁。
 *
 * 为什么还写一份到 localStorage:
 * index.html 的内联脚本在 Vue 挂载前执行(此时拿不到后端数据),只能读 localStorage。
 * 它只影响「首次绘制的那一帧」,随后 readThemeMirror 会给出权威值(后端优先)。
 */

const THEME_KEY = 'wrc-theme';

/** 写入主题镜像(UI 状态存储为权威,localStorage 仅作首帧防闪镜像) */
export function writeThemeMirror(theme: string): void {
  try {
    setItem(THEME_KEY, theme);
  } catch {
    /* ignore */
  }
  try {
    window.localStorage.setItem(THEME_KEY, theme);
  } catch {
    /* ignore */
  }
}

/** 读取主题镜像:UI 状态存储优先,回退 localStorage;非法值返回 null */
export function readThemeMirror(): 'light' | 'dark' | null {
  let raw: string | null = null;
  try {
    raw = getItem(THEME_KEY);
  } catch {
    /* ignore */
  }
  if (raw !== 'light' && raw !== 'dark') {
    try {
      raw = window.localStorage.getItem(THEME_KEY);
    } catch {
      /* ignore */
    }
  }
  return raw === 'light' || raw === 'dark' ? raw : null;
}
