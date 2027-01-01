/** 正文本地图片的登记结果:URL + 出图像素尺寸(见 App.ConversationImageView)。 */
export type ConvImageView = { url: string; w: number; h: number };
export const EMPTY_VIEW: ConvImageView = { url: '', w: 0, h: 0 };

/* 模块级缓存:虚拟滚动卸载/重挂同一条消息(或同图出现多次)时同步拿到 URL 与尺寸,
 * 不再重走一次异步宿主调用——否则重挂瞬间会闪一下「图片加载中」占位并改变消息高度,
 * 高度一变虚拟窗口又重算(measure),表现为加载图片时消息区反复跳。
 * 存的只是 URL 与两个数字(不存字节);失败也缓存空结果,不反复重试。 */
const MAX_VIEW_ENTRIES = 256;
export const viewCache = new Map<string, ConvImageView>();

export function viewKey(convId: string, path: string): string {
  return convId + '\u0000' + path;
}

export function rememberView(key: string, v: ConvImageView): void {
  if (viewCache.has(key)) viewCache.delete(key);
  viewCache.set(key, v);
  while (viewCache.size > MAX_VIEW_ENTRIES) {
    const oldest = viewCache.keys().next().value;
    if (oldest === undefined) break;
    viewCache.delete(oldest);
  }
}

export async function loadView(convId: string, path: string): Promise<ConvImageView> {
  const key = viewKey(convId, path);
  const hit = viewCache.get(key);
  if (hit) {
    rememberView(key, hit);
    return hit;
  }
  const api = window.go?.main?.App;
  let v: ConvImageView = EMPTY_VIEW;
  if (api?.ConversationImageView) {
    try {
      const got = await api.ConversationImageView(convId, path);
      v = { url: got?.url || '', w: got?.width || 0, h: got?.height || 0 };
    } catch { v = EMPTY_VIEW; }
  } else if (api?.ConversationImageURL) {
    // 旧绑定(没有带尺寸的接口):只有 URL,不预留版面
    try { v = { url: (await api.ConversationImageURL(convId, path)) || '', w: 0, h: 0 }; } catch { v = EMPTY_VIEW; }
  }
  rememberView(key, v);
  return v;
}

export function photoPath(src: string) {
  try { return decodeURI(src); } catch { return src; }
}
export function resolvePhoto(id: string, src: string, retry = false) {
  if (/^https?:\/\//i.test(src)) return { url: src, w: 0, h: 0 };
  const path = photoPath(src);
  const key = viewKey(id, path);
  if (retry) viewCache.delete(key);
  return viewCache.get(key) ?? loadView(id, path);
}
