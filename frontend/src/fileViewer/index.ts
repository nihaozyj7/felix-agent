import { useViewer } from './session';
export { useViewer, useAttachmentViewer, isHtml, type ViewerRequest } from './session';
export { default as MdBlocks } from './MdBlocks.vue';
export { default as PhotoGroup } from './PhotoGroup.vue';
export { default as RevealButton } from './RevealButton.vue';
import type { TextPreview } from '../types';
import { baseNameOf } from '../utils/workspace';

export async function revealFile(path: string): Promise<string> {
  try {
    const api = window.go?.main?.App;
    return api ? await api.RevealInExplorer(path) : '当前环境不支持资源管理器';
  } catch {
    return '打开所在位置失败';
  }
}

interface ViewerOptions {
  conversation: () => string;
  toastMsg: (message: string) => void;
  askExeConfirm: (path: string) => void;
}

export function useFileViewer({ conversation, toastMsg, askExeConfirm }: ViewerOptions) {
  const { ViewerHost, open } = useViewer();
  const revealAttachment = async (path: string) => {
    const err = await revealFile(path);
    if (err) toastMsg(err);
  };

  // 默认只预览文本或定位文件。只有用户明确选择外部打开时才交给系统程序。
  const openPath = async (raw: string, external = false) => {
    const api = window.go?.main?.App;
    if (!api) return toastMsg('浏览器预览模式不支持打开本地文件');
    try {
      const path = (await api.ResolveMessagePaths(conversation(), [raw]))[raw];
      if (typeof path !== 'string' || !path) return toastMsg(`文件或目录不存在：${raw}`);
      const info = await api.InspectPath(path);
      if (info.error) return toastMsg(info.error);
      if (info.isDir) return revealAttachment(path);
      if (external === true) {
        if (info.isExecutable) return askExeConfirm(path);
        const err = await api.OpenExternal(path);
        if (err) toastMsg(err);
        return;
      }
      if (info.isExecutable || !info.isText || /\.(?:pdf|zip|rar|7z|docx?|xlsx?|pptx?|png|jpe?g|gif|webp|mp[34]|wav|mov|dll|lnk|msix|scr)$/i.test(path)) {
        return revealAttachment(path);
      }
      const res = await api.ReadTextPreview(path);
      if (res.error) return toastMsg(res.error);
      open({ kind: 'text', path, title: baseNameOf(path), content: res.content, truncated: res.truncated });
    } catch {
      toastMsg(`打开失败：${raw}`);
    }
  };

  /** 读取交付文件的文本内容(卡片「查看」/源码预览):走 ReadTextPreview,
   * 与气泡路径预览同一条通路,不受工作区限制(用户看的是自己磁盘上的交付物),
   * 内容超过 1MB 时后端截断,这里提示一句。 */
  const readAttachment = async (path: string): Promise<string | null> => {
    const go = window.go;
    if (!go?.main?.App?.ReadTextPreview) return null;
    try {
      const res: TextPreview = await go.main.App.ReadTextPreview(path);
      if (res.error) {
        toastMsg(res.error);
        return null;
      }
      if (res.truncated) toastMsg('文件过大,仅显示前 1MB');
      return res.content;
    } catch {
      return null;
    }
  };

  return { ViewerHost, openPath, revealAttachment, readAttachment };
}
export { default as TextEditor } from './TextEditor.vue';
