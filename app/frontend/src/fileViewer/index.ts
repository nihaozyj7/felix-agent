import { h, provide, shallowRef, watch } from 'vue';
import { baseNameOf } from '../utils/workspace';
import { useViewer } from './session';
import { fileActionsKey, isPhoto, type FileActions, type FileItem } from './actions';
import AttachmentList from './AttachmentList.vue';
export { useFileActions } from './actions';
export { useViewer, type ViewerRequest } from './session';
export { default as MdBlocks } from './MdBlocks.vue';
export { default as PhotoGroup } from './PhotoGroup.vue';
export { default as RevealButton } from './RevealButton.vue';
export { default as TextEditor } from './TextEditor.vue';

interface ViewerOptions {
  conversation: () => string;
  toastMsg: (message: string) => void;
  askExeConfirm: (path: string) => void;
}

// 入口只提交意图。路径、类型、外部程序确认和过期请求统一在这里处理。
export function useFileViewer({ conversation, toastMsg, askExeConfirm }: ViewerOptions) {
  const viewer = useViewer();
  const entries = shallowRef<FileItem[]>();
  let selection = 0;
  function closeList() {
    selection++;
    entries.value = undefined;
  }
  watch(conversation, () => {
    closeList();
    viewer.current.value = undefined;
  }, { flush: 'sync' });
  watch(viewer.current, request => { if (!request) selection++; }, { flush: 'sync' });
  function ViewerHost() {
    return [entries.value && h(AttachmentList, { entries: entries.value, onClose: closeList }), h(viewer.ViewerHost)];
  }

  async function handle(raw: string, action: 'preview' | 'external' | 'reveal' | 'html', group?: FileItem[]) {
    const id = ++selection;
    const convId = conversation();
    const api = window.go?.main?.App;
    if (!api) return toastMsg('当前环境不支持打开本地文件');
    try {
      const path = (await api.ResolveMessagePaths(convId, [raw]))[raw];
      if (id !== selection) return;
      if (typeof path !== 'string' || !path) return toastMsg(`文件或目录不存在：${raw}`);
      const info = await api.InspectPath(path);
      if (id !== selection) return;
      if (info.error) return toastMsg(info.error);
      if (info.isDir || action === 'reveal') {
        const error = await api.RevealInExplorer(path);
        if (error) toastMsg(error);
        return;
      }
      if (action === 'external') {
        if (info.isExecutable) return askExeConfirm(path);
        const error = await api.OpenExternal(path);
        if (error) toastMsg(error);
        return;
      }
      const title = baseNameOf(path);
      // 普通路径点击只读源码，运行网页必须由用户明确选择。
      if (action === 'html') {
        const reload = async () => {
          const r = await api.ReadInlineHtml(convId, path);
          if (r.error) { toastMsg(r.error); return null; }
          return r.content;
        };
        const html = await reload();
        if (id === selection && html !== null) viewer.open({ kind: 'html', title: `HTML 预览 · ${title}`, html, reload });
        return;
      }
      const res = await api.PreviewConversationFile(convId, path);
      if (id !== selection) return;
      if (res.error) return toastMsg(res.error);
      if (res.kind === 'image') {
        // 宿主已确认图片类型，扩展名仅用来筛选同批邻图。原生路径不能再按 URI 解码。
        const items = group?.some(f => f.path === raw) ? group : [{ name: title, path: raw }];
        const photos = items.filter(f => f.path === raw || isPhoto(f))
          .map(f => ({ src: f.path, alt: f.name, local: true, url: f.path === raw ? res.url : undefined }));
        const start = photos.findIndex(p => p.src === raw);
        viewer.open({ kind: 'album', photos, start, convId });
      } else if (res.kind === 'text' && !/\.(?:pdf|zip|rar|7z|docx?|xlsx?|pptx?|mp[34]|wav|mov|dll|lnk|msix|scr|exe|com|msi)$/i.test(path)) {
        viewer.open({ kind: 'text', title, path, content: res.content, truncated: res.truncated });
      } else {
        viewer.open({ kind: 'other', title, path, size: info.size });
      }
    } catch {
      if (id === selection) toastMsg(`打开失败：${raw}`);
    }
  }

  const actions: FileActions = {
    list(items) { selection++; entries.value = items; },
    preview: (path, group) => handle(path, 'preview', group),
    reveal: path => handle(path, 'reveal'),
    external: path => handle(path, 'external'),
    html: path => handle(path, 'html'),
    album(photos, start) {
      if (!photos[start]) return;
      selection++;
      viewer.open({ kind: 'album', photos, start, convId: conversation() });
    },
  };
  provide(fileActionsKey, actions);
  return { ViewerHost };
}
