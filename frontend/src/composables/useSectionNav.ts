import { ref } from 'vue';

/**
 * 设置页分区导航的锚点(从 SettingsModal.vue 抽出):
 *
 * 所有设置项在同一页,导航条固定在弹窗标题栏内(左对齐);点击为平滑滚动到对应
 * section,滚动时按各分区当前位置反推高亮项。
 */

/** 内容区顶部要预留的空白:导航条已不覆盖内容(它在滚动区之外),
 * 这里只需留一点余量,让「点导航 → 分区顶端」不会紧贴滚动区上沿 */
const NAV_OFFSET = 12;

export function useSectionNav(tabs: readonly { key: string }[]) {
  /** 当前高亮的分区 key */
  const activeTab = ref(tabs[0].key);
  /** 内容区容器(模板 ref) */
  const contentEl = ref<HTMLElement | null>(null);
  /** 锚点滚动期间抑制滚动监听的「位置反推高亮」,避免高亮来回跳 */
  let spyLockUntil = 0;

  /** 滚动区的容器内坐标(相对内容区顶部) */
  const sectionOffset = (key: string): number | null => {
    const box = contentEl.value;
    if (!box) return null;
    const el = box.querySelector<HTMLElement>(`#set-sec-${key}`);
    if (!el) return null;
    return el.getBoundingClientRect().top - box.getBoundingClientRect().top + box.scrollTop;
  };

  /** 点击导航项:平滑滚动到对应分区 */
  const scrollToSection = (key: string) => {
    const box = contentEl.value;
    const top = sectionOffset(key);
    if (!box || top === null) return;
    activeTab.value = key;
    spyLockUntil = Date.now() + 600;
    box.scrollTo({ top: Math.max(0, top - NAV_OFFSET), behavior: 'smooth' });
  };

  /** 内容区滚动:按各分区当前位置反推高亮项(到头/到尾自然停靠) */
  const onContentScroll = () => {
    const box = contentEl.value;
    if (!box || Date.now() < spyLockUntil) return;
    const boxTop = box.getBoundingClientRect().top;
    let cur: string = tabs[0].key;
    for (const t of tabs) {
      const el = box.querySelector<HTMLElement>(`#set-sec-${t.key}`);
      if (!el) continue;
      if (el.getBoundingClientRect().top - boxTop <= NAV_OFFSET + 12) cur = t.key;
    }
    activeTab.value = cur;
  };

  /** 打开设置页时复位:高亮回第一项、内容区回到顶部(需在渲染后调用) */
  const resetNav = () => {
    activeTab.value = tabs[0].key;
    spyLockUntil = 0;
    if (contentEl.value) contentEl.value.scrollTop = 0;
  };

  return { activeTab, contentEl, scrollToSection, onContentScroll, resetNav };
}
