/**
 * 历史消息附图缩略图加载(模块级缓存,跨组件实例共享)。
 *
 * 用户附图在对话数据里只存路径与文件名,气泡挂载时按路径向宿主取缩略图 data URI。
 * 虚拟滚动会反复卸载/重挂同一条消息,缓存避免重复 IPC 与重复解码;失败也缓存空串,
 * 让气泡直接落到文件名占位,不反复重试。
 */
import { ref, watch, type Ref } from 'vue';
import type { MessageImage } from '../types';

const cache = new Map<string, string>();
const pending = new Map<string, Promise<string>>();

/** 取单张缩略图 data URI(失败返回空串) */
export function loadImageThumb(path: string): Promise<string> {
  const hit = cache.get(path);
  if (hit !== undefined) return Promise.resolve(hit);
  const running = pending.get(path);
  if (running) return running;

  const go = window.go;
  const api = go?.main?.App?.ImageThumb;
  if (!api) {
    // 纯浏览器预览模式:没有宿主,直接占位
    cache.set(path, '');
    return Promise.resolve('');
  }
  const task = api(path)
    .then((uri) => {
      cache.set(path, uri || '');
      return uri || '';
    })
    .catch(() => {
      cache.set(path, '');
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
