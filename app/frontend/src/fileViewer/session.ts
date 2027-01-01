import { defineAsyncComponent, h, shallowRef } from 'vue';
import TextPreview from './TextPreview.vue';
import ImagePreview from './ImagePreview.vue';
import HtmlPreview from './HtmlPreview.vue';
import PhotoViewer from './PhotoViewer.vue';
import type { Photo } from '../utils/chatMarkdown';
import { isImageFile, isTextFile } from '../utils/textFiles';

const Editor = defineAsyncComponent(() => import('./EditMessageModal.vue'));
type Reader = (path: string) => Promise<string | null>;
type FileTarget = { path: string; name: string };
export type ViewerRequest =
  | ({ kind: 'text'; title: string; path: string } & ({ content: string; truncated?: boolean } | { onRead: Reader }))
  | { kind: 'image'; title: string; path: string; src?: string }
  | { kind: 'html'; title: string; html: string; reload?: () => Promise<string | null> }
  | { kind: 'album'; photos: Photo[]; start: number; convId?: string; onOriginal: (path: string) => void }
  | { kind: 'edit'; text: string; onSave: (text: string) => void };

// 每个挂载点独立，嵌套的网页预览不会替换下层代码或编辑草稿。
export function useViewer() {
  const current = shallowRef<ViewerRequest>();
  let revision = 0;
  function open(request: ViewerRequest) {
    revision++;
    current.value = request;
  }
  function ViewerHost() {
    const request = current.value;
    if (!request) return null;
    const key = revision;
    const onClose = () => {
      if (key === revision) current.value = undefined;
    };
    const common = { key, onClose };
    switch (request.kind) {
      case 'text': {
        const { kind, ...props } = request;
        return h(TextPreview, { ...props, ...common });
      }
      case 'image': {
        const { kind, ...props } = request;
        return h(ImagePreview, { ...props, ...common });
      }
      case 'html': {
        const { kind, ...props } = request;
        return h(HtmlPreview, { ...props, ...common });
      }
      case 'album': {
        const { kind, ...props } = request;
        return h(PhotoViewer, { ...props, ...common });
      }
      case 'edit':
        return h(Editor, { ...common, text: request.text, onSave(text: string) {
          onClose();
          request.onSave(text);
        } });
    }
  }
  return { ViewerHost, open, current };
}

export const isHtml = (name: string) => /\.html?$/i.test(name);

// 交付卡片明确提供预览入口；普通消息路径不自动运行网页。
export function useAttachmentViewer(io: { onRead: Reader; onReadInlineHtml: Reader; onReveal: (path: string) => void }) {
  const { ViewerHost, open } = useViewer();
  const busy = shallowRef(false);
  let selection = 0;
  async function activate({ name: title, path }: FileTarget, source = false) {
    const id = ++selection;
    if (source) return open({ kind: 'text', title, path, onRead: io.onRead });
    if (isImageFile(title)) return open({ kind: 'image', title, path });
    if (isHtml(title)) {
      busy.value = true;
      try {
        const reload = () => io.onReadInlineHtml(path);
        const html = await reload();
        if (id === selection && html !== null) open({ kind: 'html', title: `HTML 预览 · ${title}`, html, reload });
      } finally {
        busy.value = false;
      }
    } else if (isTextFile(title)) open({ kind: 'text', title, path, onRead: io.onRead });
    else io.onReveal(path);
  }
  return { ViewerHost, busy, activate };
}
