import { computed, nextTick, ref } from 'vue';
import type { SearchHit } from '../components/SearchOverlay.vue';
import type { Conversation } from '../types';
import { segmentsToText } from '../streamModel';

/**
 * 消息搜索(从 App.vue 抽出):悬浮层的开关、关键词、范围与命中列表、点击跳转。
 */

export interface UseSearchOptions {
  /** 全部对话 */
  conversations: () => Conversation[];
  /** 当前对话 */
  active: () => Conversation | null | undefined;
  /** 当前对话 id */
  activeId: () => string | null;
  /** 切换对话 */
  onSelectConv: (convId: string) => void;
  /** 滚动定位到某条消息(经 ChatPane 暴露的 jumpToMsg) */
  onJumpToMsg: (msgId: string) => void;
}

export function useSearch(opts: UseSearchOptions) {
  const searchOpen = ref(false);
  /** 搜索关键词 */
  const searchQuery = ref('');
  /** 搜索范围:当前对话 / 全部对话 */
  const searchScope = ref<'current' | 'all'>('current');

  /** 按关键词搜索消息内容:scope=current 只搜当前对话,all 搜全部对话 */
  const searchHits = computed<SearchHit[]>(() => {
    const q = searchQuery.value.trim().toLowerCase();
    if (!q) return [];
    const cur = opts.active();
    const convs = searchScope.value === 'current' ? (cur ? [cur] : []) : opts.conversations();
    const hits: SearchHit[] = [];
    for (const c of convs) {
      for (const m of c.messages) {
        const text = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
        if (!text) continue;
        const idx = text.toLowerCase().indexOf(q);
        if (idx < 0) continue;
        const start = Math.max(0, idx - 40);
        const end = Math.min(text.length, idx + q.length + 40);
        hits.push({
          convId: c.id,
          convTitle: c.title,
          msgId: m.id,
          role: m.role,
          before: (start > 0 ? '…' : '') + text.slice(start, idx),
          match: text.slice(idx, idx + q.length),
          after: text.slice(idx + q.length, end) + (end < text.length ? '…' : ''),
        });
      }
    }
    return hits;
  });

  /** 点击搜索结果:关闭悬浮层,切到对应对话并滚动到该消息 */
  const jumpToSearchHit = (hit: SearchHit) => {
    searchOpen.value = false;
    if (hit.convId !== opts.activeId()) opts.onSelectConv(hit.convId);
    nextTick(() => {
      opts.onJumpToMsg(hit.msgId);
    });
  };

  return { searchOpen, searchQuery, searchScope, searchHits, jumpToSearchHit };
}
