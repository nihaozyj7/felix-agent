import { defineAsyncComponent, h, shallowRef } from 'vue';
import TextPreview from './TextPreview.vue';
import FileInfo from './FileInfo.vue';
import HtmlPreview from './HtmlPreview.vue';
import PhotoViewer from './PhotoViewer.vue';
import type { ViewerPhoto } from './actions';

const Editor = defineAsyncComponent(() => import('./EditMessageModal.vue'));
export type ViewerRequest =
  | { kind: 'text'; title: string; path: string; content: string; truncated?: boolean }
  | { kind: 'other'; title: string; path: string; size: number }
  | { kind: 'html'; title: string; html: string; reload?: () => Promise<string | null> }
  | { kind: 'album'; photos: ViewerPhoto[]; start: number; convId?: string }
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
      case 'other': {
        const { kind, ...props } = request;
        return h(FileInfo, { ...props, ...common });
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
