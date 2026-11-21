/**
 * 历史消息附图缩略图加载(模块级缓存,跨组件实例共享)。
 *
 * 用户附图在对话数据里只存路径与文件名,气泡挂载时按路径向宿主取缩略图 data URI。
 * 虚拟滚动会反复卸载/重挂同一条消息,缓存避免重复 IPC 与重复解码;失败也缓存空串,
 * 让气泡直接落到文件名占位,不反复重试。
 *
 * 缓存必须是「有上限」的:缩略图长边 320 / JPEG q82,但 webp·bmp 原样透传上限 2MB,
 * 单条几十 KB~数 MB;只 set 不淘汰时,浏览过多少带图消息内存就涨多少且不回落,
 * 与流式时段的堆压力叠加放大 GC 停顿。这里按 LRU 淘汰,并支持按对话清理(R13)。
 */
import { ref, watch, type Ref } from 'vue';
import type { MessageImage } from '../types';

/** 缓存条目数上限 */
const MAX_ENTRIES = 64;
/** 缓存总字符数上限(data URI 的字符数≈字节数;只按条数限制在 2MB 的图下仍可能上百 MB) */
const MAX_TOTAL_CHARS = 8 * 1024 * 1024;

/** path → data URI(按最近使用顺序排列:Map 插入序,命中时先删再插) */
const cache = new Map<string, string>();
const pending = new Map<string, Promise<string>>();
/** 缓存值的字符总数(与 cache 同步维护,用于按字节淘汰) */
let totalChars = 0;

/** 写入/刷新缓存并做 LRU 淘汰 */
function remember(path: string, uri: string): void {
  const old = cache.get(path);
  if (old !== undefined) {
    totalChars -= old.length;
    cache.delete(path);
  }
  cache.set(path, uri);
  totalChars += uri.length;
  while (cache.size > MAX_ENTRIES || totalChars > MAX_TOTAL_CHARS) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) break;
    const v = cache.get(oldest);
    if (v !== undefined) totalChars -= v.length;
    cache.delete(oldest);
  }
}

/**
 * 释放缩略图缓存(切换对话/批量卸载时调用):
 * 传 keep 时只保留这些路径(当前对话消息里的附图 + 输入区已附件),不传则全清。
 * 被释放的图下次再渲染时会重新走一次 ImageThumb,内存随「最近看过的对话」有界。
 */
export function pruneImageThumbs(keep?: Iterable<string>): void {
  const kept = keep ? new Set(keep) : null;
  for (const [path, uri] of Array.from(cache)) {
    if (kept && kept.has(path)) continue;
    totalChars -= uri.length;
    cache.delete(path);
  }
  /* 在途请求不取消:完成时会被 remember 重新写入,随后由下一次 prune 再收拾 */
}

/** 取单张缩略图 data URI(失败返回空串) */
export function loadImageThumb(path: string): Promise<string> {
  const hit = cache.get(path);
  if (hit !== undefined) {
    remember(path, hit); // 命中即「最近使用」,只调顺序不重复 IPC
    return Promise.resolve(hit);
  }
  const running = pending.get(path);
  if (running) return running;

  const go = window.go;
  const api = go?.main?.App?.ImageThumb;
  if (!api) {
    // 纯浏览器预览模式:没有宿主,直接占位
    remember(path, '');
    return Promise.resolve('');
  }
  const task = api(path)
    .then((uri) => {
      const value = uri || '';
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

/** 响应式缩略图表:Path → data URI(未加载完成的值缺省) */
export function useImageThumbs(images: Ref<MessageImage[] | undefined>) {
  const thumbs = ref<Record<string, string>>({});
  watch(
    images,
    async (list) => {
      if (!list || list.length === 0) return;
      const pairs = await Promise.all(list.map(async (img) => [img.path, await loadImageThumb(img.path)] as const));
      const next: Record<string, string> = { ...thumbs.value };
      let changed = false;
      for (const [path, uri] of pairs) {
        if (next[path] !== uri) {
          next[path] = uri;
          changed = true;
        }
      }
      if (changed) thumbs.value = next;
    },
    { immediate: true }
  );
  return thumbs;
}
