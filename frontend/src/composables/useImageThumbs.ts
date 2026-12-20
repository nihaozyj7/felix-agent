/**
 * 历史消息附图缩略图加载(模块级缓存,跨组件实例共享)。
 *
 * 用户附图在对话数据里只存路径与文件名,气泡挂载时按路径向宿主要一张缩略图 URL
 * (App.ImageThumbURL,见 localimage.go),<img src> 直接用这个 URL 取字节。
 * 虚拟滚动会反复卸载/重挂同一条消息,缓存避免重复 IPC;失败也缓存空串,
 * 让气泡直接落到文件名占位,不反复重试。
 *
 * 缓存值只是 URL(几十字符),不再存 base64:体积上限按条数控制即可,
 * 并支持按对话清理(R13)。
 */
import { ref, watch, type Ref } from 'vue';
import type { MessageImage } from '../types';

/** 缓存条目数上限 */
const MAX_ENTRIES = 256;

/** path → 缩略图 URL(按最近使用顺序排列:Map 插入序,命中时先删再插) */
const cache = new Map<string, string>();
const pending = new Map<string, Promise<string>>();

/** 写入/刷新缓存并做 LRU 淘汰 */
function remember(path: string, url: string): void {
  if (cache.has(path)) cache.delete(path);
  cache.set(path, url);
  while (cache.size > MAX_ENTRIES) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) break;
    cache.delete(oldest);
  }
}

/**
 * 释放缩略图缓存(切换对话/批量卸载时调用):
 * 传 keep 时只保留这些路径(当前对话消息里的附图 + 输入区已附件),不传则全清。
 * 被释放的图下次再渲染时会重新走一次 ImageThumbURL。
 */
export function pruneImageThumbs(keep?: Iterable<string>): void {
  const kept = keep ? new Set(keep) : null;
  for (const path of Array.from(cache.keys())) {
    if (kept && kept.has(path)) continue;
    cache.delete(path);
  }
  /* 在途请求不取消:完成时会被 remember 重新写入,随后由下一次 prune 再收拾 */
}

/** 取单张缩略图 URL(失败返回空串) */
export function loadImageThumb(path: string): Promise<string> {
  const hit = cache.get(path);
  if (hit !== undefined) {
    remember(path, hit); // 命中即「最近使用」,只调顺序不重复 IPC
    return Promise.resolve(hit);
  }
  const running = pending.get(path);
  if (running) return running;

  const go = window.go;
  const api = go?.main?.App?.ImageThumbURL;
  if (!api) {
    // 纯浏览器预览模式:没有宿主,直接占位
    remember(path, '');
    return Promise.resolve('');
  }
  const task = api(path)
    .then((url) => {
      const value = url || '';
      remember(path, value);
      return value;
    })
    .catch(() => {
      remember(path, '');
      return '';
    })
    .finally(() => pending.delete(path));
  pending.set(path, task);
  return task;
}

/** 响应式缩略图表:Path → 缩略图 URL(未加载完成的值缺省) */
export function useImageThumbs(images: Ref<MessageImage[] | undefined>) {
  const thumbs = ref<Record<string, string>>({});
  watch(
    images,
    async (list) => {
      if (!list || list.length === 0) return;
      const pairs = await Promise.all(list.map(async (img) => [img.path, await loadImageThumb(img.path)] as const));
      const next: Record<string, string> = { ...thumbs.value };
      let changed = false;
      for (const [path, url] of pairs) {
        if (next[path] !== url) {
          next[path] = url;
          changed = true;
        }
      }
      if (changed) thumbs.value = next;
    },
    { immediate: true }
  );
  return thumbs;
}
