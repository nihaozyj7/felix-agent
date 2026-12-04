import { ref } from 'vue';
import type { AttachMode, PastedImage, PastedVideo, PickedFile, PickedImage, PickedVideo } from '../types';

/* 输入区附件管理(从 App.vue 外提)。
 *
 * 这里只管「用户当前附加了什么」以及三类入口(文件对话框 / 拖放 / 粘贴)的落库规则:
 *   - 图片与视频共用单轮条数上限(与后端 agent.MaxAttachedImages 同口径,按条计);
 *   - 文件与文件夹只带路径,不占上限(不读内容、不烧视觉 token);
 *   - 三类各自存数组,另记一份 path 顺序表供输入区按添加先后横排;
 *   - 附件草稿按对话隔离,切对话时存旧取新,避免 A 的附件发到 B。
 *
 * 依赖两个宿主侧能力,由调用方注入:
 *   ensureConv: 取当前对话 id(宿主的附件落盘接口按对话分目录);
 *   toast:      错误与超限提示统一走宿主的 toast。
 */

/** 一个对话的附件草稿(顺序表与三个数组一起存,恢复时才能保持横排顺序) */
interface AttachDraft {
  images: PickedImage[];
  videos: PickedVideo[];
  files: PickedFile[];
  order: string[];
}

export interface UseAttachmentsOptions {
  /** 取当前对话 id;无对话时由宿主自行兜底 */
  ensureConv: () => string;
  /** 提示信息(超限、宿主错误) */
  toast: (msg: string) => void;
}

export function useAttachments(opts: UseAttachmentsOptions) {
  const { ensureConv, toast } = opts;

  /* 输入区已附加的图片(发送时随请求携带,发送后清空) */
  const pickedImages = ref<PickedImage[]>([]);
  /* 输入区已附加的视频(与图片共用附件栏与单轮条数上限,按条计) */
  const pickedVideos = ref<PickedVideo[]>([]);
  /* 输入区已附加的文件与文件夹(只带路径,发送时由宿主前置进用户请求;不占图片/视频条数上限) */
  const pickedFiles = ref<PickedFile[]>([]);
  /* 附件插入顺序(三类共用的 path 序列):图片/视频/文件各自存在自己的数组里,
   * 输入区要按「用户添加的先后」横排展示,只能另记一份顺序表。
   * 只用于展示;发送仍按三类各自的数组走。 */
  const attachOrder = ref<string[]>([]);
  /* 输入区附件张数上限,与后端 agent.MaxAttachedImages 共用同一口径(用户附件与 view_image 同源):
   *  启动时以后端 App.AttachImageLimit 的值为准,拿不到(纯浏览器预览)才用这里的兜底值 */
  let maxAttach = 4;
  const attachDrafts = new Map<string, AttachDraft>();

  /** 用后端下发的上限覆盖兜底值(启动时调用;非法值忽略) */
  const setLimit = (n: number): void => {
    if (typeof n === 'number' && n > 0) maxAttach = n;
  };

  /** 记录新附件在末尾(append 系列在真正加入后调用) */
  const noteAttachOrder = (paths: string[]): void => {
    if (paths.length === 0) return;
    const known = new Set(attachOrder.value);
    attachOrder.value = [...attachOrder.value, ...paths.filter((p) => p && !known.has(p))];
  };

  /** 移除某个附件时同步摘掉顺序记录 */
  const dropAttachOrder = (path: string): void => {
    attachOrder.value = attachOrder.value.filter((p) => p !== path);
  };

  /** 切走前把当前附件存进旧对话的草稿槽(没有附件则清掉该槽,不占内存) */
  const saveAttachDraft = (convId: string): void => {
    if (!convId) return;
    if (!pickedImages.value.length && !pickedVideos.value.length && !pickedFiles.value.length) {
      attachDrafts.delete(convId);
      return;
    }
    attachDrafts.set(convId, {
      images: pickedImages.value,
      videos: pickedVideos.value,
      files: pickedFiles.value,
      order: attachOrder.value,
    });
  };

  /** 丢弃某对话的附件草稿(对话被删除时调用:没有可恢复的去处了) */
  const dropAttachDraft = (convId: string): void => {
    if (convId) attachDrafts.delete(convId);
  };

  /** 切到某对话时恢复它自己的附件草稿(没有则清空输入区) */
  const restoreAttachDraft = (convId: string): void => {
    const d = convId ? attachDrafts.get(convId) : undefined;
    pickedImages.value = d ? d.images : [];
    pickedVideos.value = d ? d.videos : [];
    pickedFiles.value = d ? d.files : [];
    attachOrder.value = d ? d.order : [];
  };

  /** 输入区已用的附件条数(图片 + 视频共用 agent.MaxAttachedImages 口径,按条计) */
  const attachCount = (): number => pickedImages.value.length + pickedVideos.value.length;

  /** 清空当前附件(发送后调用) */
  const clearAttachments = (): void => {
    pickedImages.value = [];
    pickedVideos.value = [];
    pickedFiles.value = [];
    attachOrder.value = [];
  };

  /** 追加文件/文件夹附件(按路径去重;不占图片/视频条数上限——它们不读内容、不烧视觉 token) */
  const appendPickedFiles = (list: PickedFile[]): void => {
    const known = new Set(pickedFiles.value.map((f) => f.path));
    const added = list.filter((f) => f.path && !known.has(f.path));
    if (added.length === 0) return;
    pickedFiles.value = [...pickedFiles.value, ...added];
    noteAttachOrder(added.map((f) => f.path));
  };

  /** 从附件列表移除一个文件或文件夹 */
  const removePickedFile = (path: string): void => {
    pickedFiles.value = pickedFiles.value.filter((f) => f.path !== path);
    dropAttachOrder(path);
  };

  /** 从输入区附件列表移除一张图片 */
  const removePickedImage = (path: string): void => {
    pickedImages.value = pickedImages.value.filter((p) => p.path !== path);
    dropAttachOrder(path);
  };

  /** 从输入区附件列表移除一个视频 */
  const removePickedVideo = (path: string): void => {
    pickedVideos.value = pickedVideos.value.filter((p) => p.path !== path);
    dropAttachOrder(path);
  };

  /** 追加视频附件(按路径去重 + 与图片共用条数上限) */
  const appendPickedVideos = (list: PickedVideo[]): void => {
    const known = new Set(pickedVideos.value.map((p) => p.path));
    const added = list.filter((p) => p.path && !p.error && !known.has(p.path));
    if (added.length === 0) return;
    const room = maxAttach - attachCount();
    if (room <= 0) {
      toast(`一条消息最多附带 ${maxAttach} 个附件(图片+视频),请先移除部分附件`);
      return;
    }
    pickedVideos.value = [...pickedVideos.value, ...added.slice(0, room)];
    noteAttachOrder(added.slice(0, room).map((p) => p.path));
    if (added.length > room) {
      toast(`一条消息最多附带 ${maxAttach} 个附件(图片+视频),已忽略超出的 ${added.length - room} 个`);
    }
  };

  /** 追加附件(按路径去重 + 张数上限):文件选择/拖放/粘贴共用 */
  const appendPickedImages = (list: PickedImage[]): void => {
    const known = new Set(pickedImages.value.map((p) => p.path));
    const added = list.filter((p) => p.path && !p.error && !known.has(p.path));
    if (added.length === 0) return;
    const room = maxAttach - attachCount();
    if (room <= 0) {
      toast(`一条消息最多附带 ${maxAttach} 个附件(图片+视频),请先移除部分附件`);
      return;
    }
    pickedImages.value = [...pickedImages.value, ...added.slice(0, room)];
    noteAttachOrder(added.slice(0, room).map((p) => p.path));
    if (added.length > room) {
      toast(`一条消息最多附带 ${maxAttach} 个附件(图片+视频),已忽略超出的 ${added.length - room} 张`);
    }
  };

  /** 附件按钮:files=图片/视频/任意文件走同一个文件对话框,folder=选文件夹。
   *  图片与视频进附件栏,其它文件与文件夹的路径返回给输入框插入(与拖放完全同规则)。 */
  const pickAttachments = async (mode: AttachMode): Promise<string[]> => {
    const go = window.go;
    if (!go?.main?.App?.PickAttachments) {
      toast('当前为浏览器预览模式,不支持添加附件');
      return [];
    }
    try {
      if (mode === 'folder') {
        const dir = await go.main.App.PickFolder();
        if (!dir) return [];
        /* 文件夹也作为附件(不再把路径插进输入框):发送时由模型自行决定要不要 ls */
        appendPickedFiles([{ path: dir, name: dir.split(/[\\/]/).filter(Boolean).pop() || dir, isDir: true }]);
        return [];
      }
      const res = await go.main.App.PickAttachments(ensureConv());
      if (!res) return [];
      appendPickedImages(res.images || []);
      appendPickedVideos(res.videos || []);
      appendPickedFiles(res.files || []);
      if (res.errors?.length) toast(res.errors.join('\n'));
      return [];
    } catch (e) {
      toast(e instanceof Error ? e.message : '添加附件失败');
      return [];
    }
  };

  /** 剪贴板图片(Ctrl+V):data URI 交给 Go 落盘换成真实路径,再加入附件 */
  const addPastedImages = async (items: PastedImage[]): Promise<void> => {
    const go = window.go;
    if (!go?.main?.App?.SavePastedImage) {
      toast('当前为浏览器预览模式,不支持粘贴图片');
      return;
    }
    const errors: string[] = [];
    const picked: PickedImage[] = [];
    for (const it of items) {
      try {
        const pi = await go.main.App.SavePastedImage(ensureConv(), it.dataUri, it.name);
        if (pi.error) {
          errors.push(`${pi.name || '粘贴图片'}: ${pi.error}`);
          continue;
        }
        picked.push(pi);
      } catch (e) {
        errors.push(e instanceof Error ? e.message : '粘贴图片失败');
      }
    }
    appendPickedImages(picked);
    if (errors.length > 0) toast(errors.join('\n'));
  };

  /** 剪贴板视频(Ctrl+V):data URI 交给 Go 落盘换成真实路径,再加入视频附件 */
  const addPastedVideos = async (items: PastedVideo[]): Promise<void> => {
    const go = window.go;
    if (!go?.main?.App?.SavePastedVideo) {
      toast('当前为浏览器预览模式,不支持粘贴视频');
      return;
    }
    const errors: string[] = [];
    const picked: PickedVideo[] = [];
    for (const it of items) {
      try {
        const pv = await go.main.App.SavePastedVideo(ensureConv(), it.dataUri, it.name);
        if (pv.error) {
          errors.push(`${pv.name || '粘贴视频'}: ${pv.error}`);
          continue;
        }
        picked.push(pv);
      } catch (e) {
        errors.push(e instanceof Error ? e.message : '粘贴视频失败');
      }
    }
    appendPickedVideos(picked);
    if (errors.length > 0) toast(errors.join('\n'));
  };

  /** 文件/文件夹拖放到窗口:交给 Go 分流——图片与视频追加为附件,其它文件与文件夹返回给输入框插入路径。
   *  JS 侧拿不到拖入文件的真实路径(File 无 path),路径来自宿主 wails:file-drop 事件。 */
  const handleDroppedPaths = async (paths: string[]): Promise<string[]> => {
    const go = window.go;
    if (!go?.main?.App?.HandleDroppedPaths) return paths; // 浏览器预览模式:无宿主,原样插入
    try {
      const res = await go.main.App.HandleDroppedPaths(ensureConv(), paths);
      appendPickedImages(res.images || []);
      appendPickedVideos(res.videos || []);
      appendPickedFiles(res.files || []);
      if (res.errors?.length) toast(res.errors.join('\n'));
      return [];
    } catch (e) {
      toast(e instanceof Error ? e.message : '处理拖入内容失败');
      return paths;
    }
  };

  /** Ctrl+V / 右键粘贴:先让宿主读剪贴板里的文件与文件夹(资源管理器复制来的任意对象),
   *  以及只有像素没有路径的图片对象(网页/微信/Word 里复制的图片)。
   *  返回 true 表示剪贴板里确实有可落盘的附件、已按附件处理;false 时调用方走原来的文本/截图逻辑。 */
  const pasteClipboardFiles = async (): Promise<boolean> => {
    const go = window.go;
    if (!go?.main?.App?.PasteClipboardAttachments) return false;
    try {
      const res = await go.main.App.PasteClipboardAttachments(ensureConv());
      if (!res?.hasFiles && !res?.hasImages) return false;
      appendPickedImages(res.images || []);
      appendPickedVideos(res.videos || []);
      appendPickedFiles(res.files || []);
      if (res.errors?.length) toast(res.errors.join('\n'));
      return true;
    } catch (e) {
      toast(e instanceof Error ? e.message : '粘贴附件失败');
      return false;
    }
  };

  /** 粘贴的大段纯文本:落盘成对话工作区里的文件,消息里只带路径(见 Go paste_text.go)。
   *  好处是这段内容不会每轮都占着上下文,需要时由模型自己 read/grep,也能随时修改。 */
  const attachPastedText = async (text: string): Promise<void> => {
    const go = window.go;
    if (!go?.main?.App?.SavePastedText) {
      toast('当前为浏览器预览模式,不支持把粘贴内容保存为文件');
      return;
    }
    try {
      const file = await go.main.App.SavePastedText(ensureConv(), text);
      if (!file?.path) return;
      appendPickedFiles([file]);
      toast(`已把粘贴内容存为 ${file.name}(${text.length} 字),发送时只附带路径`);
    } catch (e) {
      toast(e instanceof Error ? e.message : '保存粘贴内容失败');
    }
  };

  return {
    pickedImages,
    pickedVideos,
    pickedFiles,
    attachOrder,
    setLimit,
    saveAttachDraft,
    dropAttachDraft,
    restoreAttachDraft,
    attachCount,
    clearAttachments,
    appendPickedFiles,
    appendPickedImages,
    appendPickedVideos,
    removePickedFile,
    removePickedImage,
    removePickedVideo,
    pickAttachments,
    addPastedImages,
    addPastedVideos,
    handleDroppedPaths,
    pasteClipboardFiles,
    attachPastedText,
  };
}
