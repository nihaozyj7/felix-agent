import { onMounted, onBeforeUnmount } from 'vue';
import type { Settings } from '../types';

export function useGlobalShortcuts({ toggleSidebar, toggleSettings, newConv, shortcut }: {
  toggleSidebar: () => void;
  toggleSettings: () => void;
  newConv: () => void;
  shortcut: () => Settings['settingsShortcut'];
}) {
  /* ---------- 全局快捷键 ---------- */
  const onKeyB = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b') {
      e.preventDefault(); // 阻止浏览器默认加粗
      toggleSidebar();
    }
  };

  /** 新建会话(Ctrl+N)、打开设置(Ctrl+,);输入框内不触发,避免误开/误丢输入内容 */
  const onGlobalKey = (e: KeyboardEvent) => {
    const mod = e.ctrlKey || e.metaKey;
    if (!mod || e.shiftKey || e.altKey) return;
    const t = e.target as HTMLElement | null;
    if (t && t.closest('input, textarea, select, [contenteditable]')) return;
    if (e.key.toLowerCase() === 'n') {
      e.preventDefault();
      newConv();
    } else if (e.key === ',') {
      e.preventDefault();
      toggleSettings();
    }
  };

  /** 自定义快捷键(打开/关闭设置;默认 Ctrl+Alt+K) */
  const onCustomKey = (e: KeyboardEvent) => {
    const sc = shortcut();
    if (!sc?.code) return;
    if (e.code !== sc.code) return;
    if (
      !!e.ctrlKey !== !!sc.ctrl ||
      !!e.altKey !== !!sc.alt ||
      !!e.shiftKey !== !!sc.shift ||
      !!e.metaKey !== !!sc.meta
    )
      return;
    /* 输入框内不触发,避免打字/编辑时误开设置 */
    const t = e.target as HTMLElement | null;
    if (t && t.closest('input, textarea, select, [contenteditable]')) return;
    e.preventDefault();
    toggleSettings();
  };

  onMounted(() => {
    window.addEventListener('keydown', onKeyB);
    window.addEventListener('keydown', onGlobalKey);
    window.addEventListener('keydown', onCustomKey);
  });
  onBeforeUnmount(() => {
    window.removeEventListener('keydown', onKeyB);
    window.removeEventListener('keydown', onGlobalKey);
    window.removeEventListener('keydown', onCustomKey);
  });
}
