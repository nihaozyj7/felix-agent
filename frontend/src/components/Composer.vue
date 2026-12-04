<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount, nextTick } from 'vue';
import { THINKING_LEVELS, type AttachMode, type ThinkingCaps, type ThinkingLevel, type ThinkingOption, type PastedImage, type PastedVideo, type PickedFile, type PickedImage, type PickedVideo, type HintItem, type WorkspaceFileList } from '../types';
import { AttachIcon, ChevronDownIcon, FileIcon, FolderIcon, ImageIcon, NavIcon, SendIcon, StopIcon, VideoIcon } from './icons';
import ContextMenu from './ContextMenu.vue';
import ComposerHints from './ComposerHints.vue';
import { middleEllipsis } from '../utils/attachName';
import { filterSlashCommands } from '../utils/slashCommands';
import { loadImageThumb } from '../composables/useImageThumbs';
import type { ContextMenuItem } from '../types';

const props = defineProps<{
  model: string;
  modelOptions: string[];
  thinking: ThinkingLevel;
  /** 当前模型的思考能力(后端按模型给出:可选档位、每档标签与说明;null/未传时回退通用四档) */
  thinkingCaps?: ThinkingCaps | null;
  streaming: boolean;
  /** 发送消息快捷键模式:enter=回车 / ctrl=Ctrl+回车 / shift=Shift+回车 */
  sendShortcut: 'enter' | 'ctrl' | 'shift';
  /** 草稿归属的对话 id(空串 = 尚未创建对话):输入框正文按它保存/恢复,
   *  切换对话时半句话留在原对话,切回不丢,也不会被 Enter 发到新对话 */
  draftKey: string;
  /** 已附加的图片(缩略图 + 可移除) */
  attachments: PickedImage[];
  /** 已附加的视频(首帧缩略图 + 时长 + 可移除) */
  videos: PickedVideo[];
  /** 已附加的文件与文件夹(只带路径与名称,可移除) */
  files: PickedFile[];
  /** 附件插入顺序(图片/视频/文件三类共用的 path 序列,托盘按它横排) */
  attachOrder: string[];
  onModelChange: (name: string) => void;
  onThinkingChange: (level: ThinkingLevel) => void;
  /** 对话导航浮层开关 */
  onToggleNav: () => void;
  /** 自动批准开关(仅当前对话):勾选后自动同意所有审批项,AI 提问 5 分钟后自动跳过 */
  autoApprove: boolean;
  onAutoApproveChange: (on: boolean) => void;
  onSend: (text: string) => void;
  onStop: () => void;
  /** 附件按钮菜单(files=任意文件/图片/视频,folder=选文件夹):
   *  父组件把结果全部放进附件列表(不再往输入框插路径),返回值为兜底插入的路径 */
  onAttach: (mode: AttachMode) => Promise<string[]>;
  onRemoveAttachment: (path: string) => void;
  onRemoveVideo: (path: string) => void;
  /** 移除一个文件或文件夹附件 */
  onRemoveFile: (path: string) => void;
  /** 文件/文件夹拖放到窗口:把真实路径交给宿主分流并进附件列表;
   *  返回非空时才作为兜底插进输入框(宿主不可用时) */
  onDropPaths: (paths: string[]) => Promise<string[]>;
  /** 剪贴板里的图片(读取为 data URI 后交给宿主落盘成附件) */
  onPasteImages: (images: PastedImage[]) => void | Promise<void>;
  /** 剪贴板里的视频(读取为 data URI 后交给宿主落盘成视频附件) */
  onPasteVideos: (videos: PastedVideo[]) => void | Promise<void>;
  /** 先尝试用宿主读剪贴板里的文件/文件夹路径(资源管理器复制后粘贴)。
   *  返回 true 表示已作为附件处理,调用方应跳过原来的文本/位图粘贴逻辑 */
  onPasteFiles: () => Promise<boolean>;
  /** 大段纯文本粘贴:交给宿主落盘成工作区文件,消息里只带路径(不长期占上下文、随时可读可改) */
  onPasteText: (text: string) => Promise<void> | void;
}>();

/* ---------- 思考档位选择(下拉框,按当前模型自适应) ---------- */
/** 可选档位:后端按模型能力给出(取不到时回退通用四档)。
 *  当前档位不在可选项里时(例如从能关思考的模型切到关不掉的模型)追加一项
 *  「不适用」只用于显示,避免下拉框里没有任何选中项;请求仍按原档位下发,
 *  后端会降级处理(未收录模型的参数一律不注入,即服务端默认)。 */
const thinkingOptions = computed<ThinkingOption[]>(() => {
  const caps = props.thinkingCaps;
  const base: ThinkingOption[] = caps && caps.options.length ? caps.options : THINKING_LEVELS.map((o) => ({ ...o }));
  if (base.some((o) => o.value === props.thinking)) return base;
  const level = THINKING_LEVELS.find((o) => o.value === props.thinking);
  return [
    ...base,
    {
      value: props.thinking,
      label: level?.label || props.thinking,
      short: '默认',
      desc: '该模型不支持此档位,按服务端默认处理',
    },
  ];
});

/** 后端档位名 → 下拉里的短名(「中强度」→「中」、「开启思考」→「开」) */
const THINK_LEVEL_NAME: Record<string, string> = {
  低强度: '低',
  中强度: '中',
  高强度: '高',
  开启思考: '开',
};

/** 下拉框显示文案:取消左侧「思考」标签后,文案要自己说清楚是什么。
 *  off 档保留后端的原始措辞(「关闭思考」/「跟随默认」),其余档统一写成「思考程度: 中」 */
const thinkDisplay = (o: ThinkingOption): string =>
  o.value === 'off' ? o.label : `思考程度: ${THINK_LEVEL_NAME[o.label] ?? o.label}`;

/** 当前档位的悬浮说明:label + 该档实际下发什么 */
const optionTitle = (o: ThinkingOption): string => (o.desc ? `${o.label}:${o.desc}` : o.label);

/** 整组的悬浮说明:优先用后端给的模型专属说明(为什么不可关闭/选了会怎样) */
const thinkingTitle = computed(() => {
  const note = props.thinkingCaps?.note;
  const tail = '只对当前对话生效;是否展示思考内容由回复中是否存在思考过程决定';
  return note ? `思考强度 · ${note}(${tail})` : `选择该对话请求模型时的思考强度(${tail};部分模型仅支持开关,强度档位会折叠为开/关)`;
});

const text = ref('');
/* 正文草稿按对话隔离:切换对话时把当前正文存进旧对话的槽,再恢复目标对话的草稿。
 * 之前正文是单一 ref,切对话后原样保留 → 在 A 打的半句会被 Enter 发到 B,A 的草稿也丢了。
 * 附件草稿在 App 层按同样的 convId 保存(见 App.vue 的 attachDrafts)。 */
const drafts = new Map<string, string>();
watch(
  () => props.draftKey,
  (key, oldKey) => {
    if (oldKey !== undefined) drafts.set(oldKey, text.value);
    text.value = drafts.get(key) ?? '';
    // 切对话:@ 的工作区清单与候选浮层都属于上一个对话,不能带过来
    wsFiles.value = null;
    closeHint();
  }
);
const taRef = ref<HTMLTextAreaElement | null>(null);
/** 输入框容器(拖放高亮 / 闪光的作用目标) */
const boxRef = ref<HTMLDivElement | null>(null);

/* 拖放 / 粘贴的视觉反馈:悬停呼吸 + 落下闪光 */
const dropHot = ref(false);
const dropFlash = ref(false);
let flashTimer: number | undefined;

/** 拖拽内容里是否带文件(纯文本拖拽不参与高亮) */
const dragHasFiles = (e: DragEvent): boolean => {
  const types = e.dataTransfer?.types;
  return !!types && Array.from(types).includes('Files');
};

const onDragOver = (e: DragEvent) => {
  if (!dragHasFiles(e)) return;
  e.preventDefault(); // 阻止 WebView 默认行为(把文件当导航目标)
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
  dropHot.value = true;
};

const onDragLeave = (e: DragEvent) => {
  const box = boxRef.value;
  // relatedTarget 仍在容器内(在子元素间移动)时保持高亮
  if (!box || !e.relatedTarget || !box.contains(e.relatedTarget as Node)) dropHot.value = false;
};

const onDropLocal = (e: DragEvent) => {
  dropHot.value = false;
  // 真实路径由宿主 wails:file-drop 事件给出,这里只阻止默认行为并闪一下反馈
  if (dragHasFiles(e)) e.preventDefault();
};

/** 落下 / 粘贴成功后闪一下输入框(先复位再触发,保证连续操作也能重播动画) */
const flashComposer = () => {
  dropFlash.value = false;
  window.clearTimeout(flashTimer);
  requestAnimationFrame(() => {
    dropFlash.value = true;
    flashTimer = window.setTimeout(() => (dropFlash.value = false), 560);
  });
};

const trimmed = computed(() => text.value.trim());

/* 自动增高:默认两行(rows=2),内容更高时随内容增长,上限 228px(10 行),与 CSS max-height 保持一致 */
const syncHeight = () => {
  const ta = taRef.value;
  if (!ta) return;
  ta.style.height = 'auto';
  // 以 rows 决定的高度(两行)为下限,避免内容不足两行时被 scrollHeight 缩回一行
  ta.style.height = Math.max(ta.clientHeight, Math.min(ta.scrollHeight, 228)) + 'px';
};

/* flush: 'post' —— 必须在 DOM 已写入新文本之后再量高度。
 * 默认 pre 阶段 textarea 里还是旧内容,发送清空(或删字)时量到的是撑开后的高度,
 * 于是字已清空、输入框却停在高位不回落。 */
watch(text, syncHeight, { flush: 'post' });

/** 统一附件条目:三类附件在托盘里按插入顺序横排,所以先合成一条列表。
 *  kind 只用于选图标与预览方式,发送链路仍按三类各自的数组走(不改)。 */
type AttachKind = 'image' | 'video' | 'file' | 'dir';
interface AttachItem {
  kind: AttachKind;
  path: string;
  name: string;
  /** 托盘里显示的短名:名字过长时中间省略、保留扩展名(见 utils/attachName.ts)。
   *  浮层(宽)里仍用完整 name,title 也始终是完整路径。 */
  shortName: string;
  /** 图片/视频的缩略图 data URI(图片按路径向宿主取小图,视频取首帧) */
  thumb?: string;
  durationSec?: number;
}

/** 托盘条目的名字上限:max-width 220px 下名字可用约 171px,11.5px 字号下一个半角字符约 6.2px
 *  ⇒ 27 个单位(≈167px,留 4px 余量防估算偏差)。短名字不受影响(chip 自适应收窄)。 */
const ATTACH_NAME_UNITS = 27;

/** 图片缩略图:按路径向宿主要 ≤320px 小图(模块级缓存,见 composables/useImageThumbs)。
 *  不再让后端把整份文件读成 base64 过 IPC —— 20MB 的图会变成 27MB 字符串。 */
const imageThumbs = ref<Record<string, string>>({});
watch(
  () => props.attachments.map((img) => img.path),
  async (paths) => {
    if (!paths || paths.length === 0) return;
    const pairs = await Promise.all(paths.map(async (p) => [p, await loadImageThumb(p)] as const));
    const next: Record<string, string> = { ...imageThumbs.value };
    let changed = false;
    for (const [p, uri] of pairs) {
      if (next[p] !== uri) {
        next[p] = uri;
        changed = true;
      }
    }
    if (changed) imageThumbs.value = next;
  },
  { immediate: true },
);

const attachItems = computed<AttachItem[]>(() => {  const byPath = new Map<string, Omit<AttachItem, 'shortName'>>();
  for (const img of props.attachments) {
    byPath.set(img.path, { kind: 'image', path: img.path, name: img.name, thumb: imageThumbs.value[img.path] });
  }
  for (const v of props.videos) {
    byPath.set(v.path, { kind: 'video', path: v.path, name: v.name, thumb: v.thumb, durationSec: v.durationSec });
  }
  for (const f of props.files) {
    byPath.set(f.path, { kind: f.isDir ? 'dir' : 'file', path: f.path, name: f.name });
  }
  const ordered: Array<Omit<AttachItem, 'shortName'>> = [];
  const seen = new Set<string>();
  // 先按插入顺序取;顺序表里没有的(理论上不该出现)接在末尾,保证条目不丢
  for (const p of props.attachOrder) {
    const it = byPath.get(p);
    if (it && !seen.has(p)) {
      ordered.push(it);
      seen.add(p);
    }
  }
  for (const [p, it] of byPath) if (!seen.has(p)) ordered.push(it);
  // 名字只在超过条目最大宽度时才中间省略(决定 chip 宽度的仍是短名本身)
  return ordered.map((it) => ({ ...it, shortName: middleEllipsis(it.name, ATTACH_NAME_UNITS) }));
});

/** 移除一个附件(按类别分派到对应的移除回调;发送链路本身不做分类,只有展示要分流) */
const removeItem = (it: AttachItem): void => {
  // 条目被移除后 mouseleave 不会再触发(chip 已从 DOM 摘除),预览层会永久挂在屏幕上,
  // 所以这里主动收起预览并作废在途的读取结果。
  hidePreview();
  if (it.kind === 'image') props.onRemoveAttachment(it.path);
  else if (it.kind === 'video') props.onRemoveVideo(it.path);
  else props.onRemoveFile(it.path);
};

/* ============ 单行折叠(溢出收进「+N」) ============
 * 托盘固定单行:放不下的条目不再换行,折叠成末尾的「+N」按钮(R3 点开看全部)。
 * 折叠个数靠实测宽度得出,每个条目的自然宽度按 path 缓存 —— 条目被折叠出 DOM 后
 * 宽度就量不到了,不缓存的话窗口一变窄就会一路塌缩到只剩一个,再也长不回来。
 * 计算只依赖「缓存宽度 + 容器宽度」,不做「先渲染全部再裁」的循环,避免自激抖动。 */
const TRAY_GAP = 6; // 与 .attach-tray 的 gap-1.5 一致
const TRAY_PLUS_W = 52; // 「+N」按钮(含与前一项的间距),按三位数预留
const trayEl = ref<HTMLElement | null>(null);
const chipEls = ref<(HTMLElement | null)[]>([]);
const setChipEl = (el: unknown, i: number): void => {
  chipEls.value[i] = (el as HTMLElement) ?? null;
};
const chipWidths = new Map<string, number>();
/** 托盘里实际展示的条目数(Infinity = 全部展示) */
const visibleCount = ref(Number.POSITIVE_INFINITY);
const visibleItems = computed(() => attachItems.value.slice(0, visibleCount.value));
const hiddenCount = computed(() => Math.max(0, attachItems.value.length - visibleItems.value.length));

let measureRaf = 0;
let trayObserver: ResizeObserver | null = null;
const scheduleMeasure = (): void => {
  if (measureRaf) return;
  measureRaf = requestAnimationFrame(() => {
    measureRaf = 0;
    measureTray();
  });
};

const measureTray = (): void => {
  const tray = trayEl.value;
  const items = attachItems.value;
  if (!items.length) {
    visibleCount.value = Number.POSITIVE_INFINITY;
    return;
  }
  const avail = tray?.clientWidth ?? 0;
  if (!avail) return;
  // 已渲染的顺手重量一次(名字或字号变了也能跟上),未渲染的沿用缓存
  chipEls.value.forEach((el, i) => {
    const it = items[i];
    if (el && it) chipWidths.set(it.path, el.offsetWidth);
  });
  if (items.some((it) => !chipWidths.has(it.path))) {
    // 有新条目还没量过:先放开展示一帧拿到自然宽度,下一帧再算折叠
    if (visibleCount.value !== Number.POSITIVE_INFINITY) {
      visibleCount.value = Number.POSITIVE_INFINITY;
      nextTick(scheduleMeasure);
    }
    return;
  }
  let total = 0;
  items.forEach((it, i) => {
    total += (i ? TRAY_GAP : 0) + (chipWidths.get(it.path) ?? 0);
  });
  if (total <= avail) {
    visibleCount.value = Number.POSITIVE_INFINITY;
    return;
  }
  // 放不下:为「+N」预留宽度后从左往右累加,到放不下为止
  const limit = avail - TRAY_PLUS_W;
  let sum = 0;
  let k = 0;
  for (let i = 0; i < items.length; i++) {
    const w = (i ? TRAY_GAP : 0) + (chipWidths.get(items[i].path) ?? 0);
    if (sum + w > limit) break;
    sum += w;
    k++;
  }
  // 至少留一个条目,否则托盘只剩一个「+N」看不出内容
  visibleCount.value = Math.max(1, Math.min(k, items.length - 1));
};

// 托盘宽度随窗口/父容器变化时重算;托盘是绝对定位(left/right 撑满),内容变化不改自身宽度,不会自激
watch(trayEl, (el, old) => {
  if (!trayObserver) return;
  if (old) trayObserver.unobserve(old);
  if (el) trayObserver.observe(el);
});
watch(attachItems, () => nextTick(scheduleMeasure));
onMounted(() => {
  trayObserver = new ResizeObserver(scheduleMeasure);
  if (trayEl.value) trayObserver.observe(trayEl.value);
  scheduleMeasure();
});
onBeforeUnmount(() => {
  trayObserver?.disconnect();
  trayObserver = null;
  if (measureRaf) cancelAnimationFrame(measureRaf);
});

/* ============ 托盘悬浮预览 ============
 * 图片/视频直接给缩略图;文本文件读前若干行(ReadTextPreview);文件夹与其它文件只给一句说明。
 * 探测走 InspectPath(目录 / 文本 / 二进制),结果按 path 缓存,避免反复读盘。 */
interface HoverPreview {
  left: number;
  top: number;
  item: AttachItem;
  /** top=卡片挂在条目正上方(托盘条目);side=卡片挂在条目右侧(浮层里的条目) */
  anchor: 'top' | 'side';
  /** 文本文件的前若干行 */
  text?: string;
  truncated?: boolean;
  /** 非文本的说明(文件夹 / 大小 / 错误) */
  info?: string;
  loading?: boolean;
}
const preview = ref<HoverPreview | null>(null);
/** 每个 path 的探测结果缓存(文本内容 / 说明) */
const previewCache = new Map<string, { text?: string; truncated?: boolean; info?: string }>();
/** 递增令牌:异步读取回来时若已换到别的条目或已移出,丢弃结果 */
let previewToken = 0;
const PREVIEW_TEXT_MAX = 700;

/** 人类可读的大小(预览里只给个量级) */
const formatSize = (n: number): string => {
  if (!n || n <= 0) return '0 B';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
};

const showPreview = async (it: AttachItem, e: MouseEvent, anchor: 'top' | 'side' = 'top'): Promise<void> => {
  const el = e.currentTarget as HTMLElement | null;
  const rect = el?.getBoundingClientRect();
  const token = ++previewToken;
  // side 锚点:让卡片出现在条目右侧并垂直居中,避免盖住浮层里正在看的那一列
  const base: HoverPreview = {
    left: anchor === 'side' ? (rect?.right ?? 0) : (rect?.left ?? 0),
    top: anchor === 'side' ? (rect ? rect.top + rect.height / 2 : 0) : (rect?.top ?? 0),
    item: it,
    anchor,
  };
  preview.value = base;
  // 图片/视频的画面已在条目数据里,不用读盘
  if (it.kind === 'image' || it.kind === 'video') return;

  const cached = previewCache.get(it.path);
  if (cached) {
    preview.value = { ...base, ...cached };
    return;
  }
  const go = window.go;
  if (!go?.main?.App?.InspectPath) {
    // 浏览器预览模式:没有宿主能力,只给类别
    preview.value = { ...base, info: it.kind === 'dir' ? '文件夹' : '文件' };
    return;
  }
  preview.value = { ...base, loading: true };
  try {
    const ins = await go.main.App.InspectPath(it.path);
    if (token !== previewToken) return;
    let next: { text?: string; truncated?: boolean; info?: string };
    if (ins.error) {
      next = { info: ins.error };
    } else if (ins.isDir) {
      next = { info: '文件夹' };
    } else if (ins.isText) {
      const tp = await go.main.App.ReadTextPreview(it.path);
      if (token !== previewToken) return;
      next = tp.error
        ? { info: tp.error }
        : { text: (tp.content || '').slice(0, PREVIEW_TEXT_MAX), truncated: tp.truncated || (tp.content || '').length > PREVIEW_TEXT_MAX };
    } else {
      next = { info: `二进制/非文本文件 · ${formatSize(ins.size)}` };
    }
    previewCache.set(it.path, next);
    if (preview.value) preview.value = { ...base, ...next };
  } catch (err) {
    if (token !== previewToken) return;
    preview.value = { ...base, info: err instanceof Error ? err.message : '读取失败' };
  }
};

/** 移出条目:取消未完成的读取,收起预览 */
const hidePreview = (): void => {
  previewToken++;
  preview.value = null;
};

/* 溢出浮层:托盘单行放不下的条目折叠成「+N」,点它弹出这个浮层列出全部附件。
 * 浮层是 Composer 根的直接子节点(不能放进托盘,托盘的 overflow:hidden 会把它裁掉)。 */
const overflowOpen = ref(false);
const toggleOverflow = (): void => {
  hidePreview();
  overflowOpen.value = !overflowOpen.value;
};
const closeOverflow = (): void => {
  overflowOpen.value = false;
  hidePreview();
};
// 附件减到能全部放下时,浮层没有存在理由,自动收起
watch([visibleCount, attachItems], () => {
  if (overflowOpen.value && hiddenCount.value === 0) overflowOpen.value = false;
});

/** 聚焦输入框(打开应用、新建对话时用,父组件经 ref 调用) */
const focusInput = () => taRef.value?.focus();

/** 把一批路径按行追加到输入框末尾(光标落到末尾,方便接着输入)。
 *  仅作为兜底:正常情况下附件一律进附件列表,路径不再插进输入框。 */
const insertPaths = (paths: string[]) => {
  const list = paths.filter((p) => p && p.trim());
  if (!list.length) return;
  const cur = text.value;
  const sep = !cur ? '' : cur.endsWith('\n') ? '' : '\n';
  text.value = cur + sep + list.map((p) => p.trim()).join('\n');
  void nextTick(() => {
    focusInput();
    const ta = taRef.value;
    if (ta) ta.setSelectionRange(ta.value.length, ta.value.length);
  });
};

/* 附件按钮下拉菜单:一个按钮统筹「图片 / 视频 / 任意文件」与「文件夹」两条入口 */
const attachMenu = ref(false);
const attachWrapRef = ref<HTMLDivElement | null>(null);

const toggleAttachMenu = () => {
  attachMenu.value = !attachMenu.value;
};

/** 选中菜单项:关闭菜单 → 交给父组件弹选择框 → 把返回路径追加进输入框 */
const chooseAttach = async (mode: AttachMode) => {
  attachMenu.value = false;
  try {
    const toInsert = await props.onAttach(mode);
    insertPaths(toInsert || []);
  } catch {
    /* 父组件已经提示过失败原因 */
  }
  flashComposer();
};

/** 点击菜单外部 / 按 Esc 时关闭菜单 */
const onDocPointerDown = (e: MouseEvent) => {
  if (!attachMenu.value) return;
  const wrap = attachWrapRef.value;
  if (wrap && e.target instanceof Node && !wrap.contains(e.target)) attachMenu.value = false;
};
const onDocKeyDown = (e: KeyboardEvent) => {
  if (e.key === 'Escape') attachMenu.value = false;
};

/** 处理一次文件拖放(路径由宿主 wails:file-drop 事件给出,JS 本身拿不到) */
const handleDropped = async (paths: string[]) => {
  if (!paths?.length) return;
  try {
    const toInsert = await props.onDropPaths(paths);
    insertPaths(toInsert);
  } catch {
    insertPaths(paths); // 宿主处理失败时退化为原样插入路径
  }
  flashComposer();
};

/* 监听宿主文件拖放(开启 Options.DragAndDrop.EnableFileDrop 后 wails:file-drop 事件才存在) */
let unsubDrop: (() => void) | undefined;

/* 打开应用时自动聚焦输入框;顺带挂上拖放监听。
 * 第二个参数 useDropTarget 必须传 false:Wails 默认 true,只在带 .drop-target 类的元素上
 * 落下才回调(我们没有任何 .drop-target 元素),表现为「拖进窗口毫无反应」且不报错。
 * 传 false 后整个窗口都是投放目标。 */
onMounted(() => {
  focusInput();
  document.addEventListener('mousedown', onDocPointerDown);
  document.addEventListener('keydown', onDocKeyDown);
  const rt = window.runtime;
  if (!rt?.OnFileDrop) return;
  rt.OnFileDrop((_x, _y, paths) => void handleDropped(paths), false);
  unsubDrop = () => window.runtime?.OnFileDropOff?.();
});

onBeforeUnmount(() => {
  unsubDrop?.();
  unsubDrop = undefined;
  document.removeEventListener('mousedown', onDocPointerDown);
  document.removeEventListener('keydown', onDocKeyDown);
  window.clearTimeout(flashTimer);
});

/** 把 File/Blob 读成 data URI(剪贴板图片在浏览器侧只能这样取内容) */
const readAsDataURL = (blob: Blob): Promise<string> =>
  new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result || ''));
    reader.onerror = () => reject(new Error('读取剪贴板图片失败'));
    reader.readAsDataURL(blob);
  });

/** 同步快照剪贴板事件里的全部 File。
 *  DataTransfer 只在事件派发期间有效:onPaste 里一旦 await(宿主读剪贴板),
 *  事件循环让出后 Chromium 会清空它的 store,之后读 dt.files / dt.items 只会得到空列表,
 *  图片就被静默丢掉。所以必须在第一个 await 之前把 File 抓成数组。 */
const clipboardFiles = (dt: DataTransfer): File[] => {
  const out: File[] = [];
  for (const f of Array.from(dt.files || [])) out.push(f);
  for (const item of Array.from(dt.items || [])) {
    if (item.kind !== 'file') continue;
    const f = item.getAsFile();
    if (f) out.push(f);
  }
  // 同一个文件可能同时出现在 files 与 items 里,按名字+大小+类型去重
  const seen = new Set<string>();
  return out.filter((f) => {
    const key = `${f.name}|${f.size}|${f.type}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
};

/** 从剪贴板快照里挑出图片(截图工具一般放在 files,部分来源只给 items) */
const clipboardImages = (files: File[]): File[] => {
  return files.filter((f) => (f.type || '').startsWith('image/'));
};

/** 视频扩展名兜底(某些来源粘贴视频时 File.type 为空) */
const VIDEO_EXTS = ['.mp4', '.m4v', '.mov', '.mkv', '.webm', '.avi', '.flv'];
const isVideoFileName = (name: string): boolean => {
  const lower = (name || '').toLowerCase();
  return VIDEO_EXTS.some((ext) => lower.endsWith(ext));
};

/** 从剪贴板快照里挑出视频(从资源管理器复制文件后粘贴走这条路) */
const clipboardVideos = (files: File[]): File[] => {
  return files.filter((f) => (f.type || '').startsWith('video/') || isVideoFileName(f.name));
};

/** 粘贴的纯文本超过任一阈值就落盘成文件:字符数够多或行数够多都算「大段」 */
const PASTE_TEXT_MAX_CHARS = 2000;
const PASTE_TEXT_MAX_LINES = 40;

/** 是否是该落盘的大段文本(纯文本粘贴时用) */
const isLargePastedText = (text: string): boolean => {
  if (!text) return false;
  if (text.length >= PASTE_TEXT_MAX_CHARS) return true;
  let newlines = 0;
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 10) newlines++;
  }
  return newlines + 1 >= PASTE_TEXT_MAX_LINES;
};

/** Ctrl+V 粘贴:先由宿主读剪贴板里的文件/文件夹路径(任意对象),
 *  拿不到文件格式再退回「图片/视频转附件、纯文本交给浏览器」的老逻辑 */
const onPaste = async (e: ClipboardEvent) => {
  const dt = e.clipboardData;
  // 必须先同步快照(理由见 clipboardFiles):下面的 await 之后 DataTransfer 已失效
  const files = dt ? clipboardFiles(dt) : [];
  /* 大段纯文本:落盘成工作区文件,消息里只带路径(理由见 Go paste_text.go)。
   * 剪贴板里同时有文件对象(图片/文件)时不接管,交给下面的分支。 */
  const pastedText = dt ? dt.getData('text/plain') : '';
  const bigText = files.length === 0 && isLargePastedText(pastedText);
  // preventDefault 必须在同步阶段调用:await 之后再拦已经晚了,文本会先插进输入框
  if (bigText) e.preventDefault();
  /* 资源管理器复制文件/文件夹后粘贴:JS 的 File 拿不到真实路径、文件夹完全读不到内容,
   * 只能由宿主读剪贴板 CF_HDROP(见 Go clipboard_windows.go) */
  let handled = false;
  try {
    handled = await props.onPasteFiles();
  } catch {
    handled = false;
  }
  if (handled) {
    e.preventDefault();
    flashComposer();
    return;
  }
  if (bigText) {
    await props.onPasteText(pastedText);
    flashComposer();
    return;
  }
  const images = clipboardImages(files);
  const videos = clipboardVideos(files);
  if (images.length === 0 && videos.length === 0) return;
  e.preventDefault();
  if (images.length > 0) {
    const items: PastedImage[] = [];
    for (const f of images) {
      try {
        items.push({ dataUri: await readAsDataURL(f), name: f.name || '' });
      } catch {
        /* 单张读取失败不影响其它 */
      }
    }
    if (items.length > 0) await props.onPasteImages(items);
  }
  if (videos.length > 0) {
    const items: PastedVideo[] = [];
    for (const f of videos) {
      try {
        items.push({ dataUri: await readAsDataURL(f), name: f.name || '' });
      } catch {
        /* 单个读取失败不影响其它 */
      }
    }
    if (items.length > 0) await props.onPasteVideos(items);
  }
  flashComposer();
};

/* ============ 输入区候选浮层:`/` 指令 与 `@` 文件引用 ============
 * 触发规则:光标前那个 token(行首或空白之后到光标之间)以 / 或 @ 开头时弹出,
 * 继续输入即作为过滤词,出现空白/换行即收起。选中后:
 *   /指令 → 把该指令的提示词替换掉 token 填进输入框(用户可再补充说明后发送);
 *   @文件 → 删掉 token,把绝对路径交给既有附件链路(props.onDropPaths)进附件托盘,
 *           与拖放/粘贴完全同一条路,发送时仍只带原绝对路径。
 * 指令表见 utils/slashCommands.ts;文件清单来自后端 ListWorkspaceFiles(一次取全,本地过滤)。 */
type HintKind = 'slash' | 'at';
interface HintState {
  kind: HintKind;
  /** 触发符在正文里的下标(替换/删除文本时从这里开始切) */
  start: number;
  /** 已输入的命令名或路径片段(不含触发符) */
  query: string;
}

const hint = ref<HintState | null>(null);
const hintIndex = ref(0);

/* @ 用的工作区清单:按对话 id 缓存,短 TTL —— 工作区会被对话自身的工具改动,
 * 缓存太久会 @ 不到刚写出来的文件;TTL 内复用,避免每敲一个字符都问后端。 */
interface WsCacheEntry {
  list: WorkspaceFileList;
  at: number;
}
const WS_FILE_CACHE_MS = 5000;
const wsFileCache = new Map<string, WsCacheEntry>();
const wsFiles = ref<WorkspaceFileList | null>(null);
let wsLoading = false;

const ensureWorkspaceFiles = async (): Promise<void> => {
  const convId = props.draftKey;
  const cached = convId ? wsFileCache.get(convId) : undefined;
  if (cached && Date.now() - cached.at < WS_FILE_CACHE_MS) {
    wsFiles.value = cached.list;
    return;
  }
  wsFiles.value = cached ? cached.list : null;
  if (wsLoading) return;
  const go = window.go;
  if (!go?.main?.App?.ListWorkspaceFiles) {
    wsFiles.value = { root: '', entries: [], truncated: false, error: '浏览器预览模式没有工作区' };
    return;
  }
  wsLoading = true;
  try {
    const list = await go.main.App.ListWorkspaceFiles(convId);
    if (convId) wsFileCache.set(convId, { list, at: Date.now() });
    if (props.draftKey === convId) wsFiles.value = list;
  } catch (e) {
    wsFiles.value = { root: '', entries: [], truncated: false, error: e instanceof Error ? e.message : '读取工作区失败' };
  } finally {
    wsLoading = false;
  }
};

/** 浮层一次最多列出的候选条数(@ 场景) */
const AT_LIST_LIMIT = 50;

/** 工作区条目按过滤词打分排序:文件名前缀命中 > 文件名包含 > 路径包含;
 *  同分时浅层优先、再按字典序,保证 query 为空时先给顶层常用文件。 */
const filterWorkspaceEntries = (entries: WorkspaceFileList['entries'], query: string): HintItem[] => {
  const q = query.toLowerCase().replace(/\\/g, '/');
  const scored: Array<{ item: HintItem; score: number; depth: number }> = [];
  for (const e of entries) {
    const rel = e.rel.toLowerCase();
    const base = rel.replace(/\/$/, '').split('/').pop() || rel;
    let score: number;
    if (!q) score = 0;
    else if (base.startsWith(q)) score = 0;
    else if (base.includes(q)) score = 1;
    else if (rel.includes(q)) score = 2;
    else continue;
    scored.push({
      item: { key: e.rel, label: e.rel, mark: '@', isDir: e.isDir },
      score,
      depth: rel.replace(/\/$/, '').split('/').length,
    });
  }
  scored.sort((a, b) => a.score - b.score || a.depth - b.depth || a.item.label.localeCompare(b.item.label));
  return scored.slice(0, AT_LIST_LIMIT).map((s) => s.item);
};

const hintItems = computed<HintItem[]>(() => {
  const h = hint.value;
  if (!h) return [];
  if (h.kind === 'slash') {
    return filterSlashCommands(h.query).map((c) => ({
      key: c.key,
      label: c.label,
      desc: `/${c.key} · ${c.desc}`,
      mark: '/',
    }));
  }
  const list = wsFiles.value;
  if (!list || list.error) return [];
  return filterWorkspaceEntries(list.entries, h.query);
});

const hintEmptyText = computed(() => {
  const h = hint.value;
  if (!h) return '';
  if (h.kind === 'slash') return '没有匹配的指令';
  const list = wsFiles.value;
  if (!list) return '正在读取工作区文件…';
  if (list.error) return list.error;
  if (list.entries.length === 0) return '当前对话的工作区里还没有文件';
  return '没有匹配的文件或文件夹';
});

const hintFoot = computed(() => {
  const base = '↑↓ 选择 · Enter / Tab 确认 · Esc 关闭';
  if (hint.value?.kind === 'at' && wsFiles.value?.truncated) {
    return `工作区文件较多,只列出前 ${wsFiles.value.entries.length} 项;输入文件名可缩小范围 · ${base}`;
  }
  return base;
});

const closeHint = (): void => {
  hint.value = null;
  hintIndex.value = 0;
};

/** 记下当前触发状态(query 变了只重置高亮;从别处切到 @ 时才去取工作区清单) */
const setHint = (next: HintState): void => {
  const prev = hint.value;
  hint.value = next;
  if (!prev || prev.kind !== next.kind || prev.start !== next.start) hintIndex.value = 0;
  if (!prev || prev.query !== next.query) hintIndex.value = 0;
  if (next.kind === 'at' && (!prev || prev.kind !== 'at' || prev.start !== next.start)) {
    void ensureWorkspaceFiles();
  }
};

/** 按光标位置重算触发状态(输入、点击、移动光标后都调用) */
const syncHint = (): void => {
  const ta = taRef.value;
  if (!ta || composing) {
    closeHint();
    return;
  }
  const caret = ta.selectionStart ?? 0;
  // 有选区(拖选一段)时不弹:此时的替换语义不明确
  if ((ta.selectionEnd ?? 0) !== caret) {
    closeHint();
    return;
  }
  const before = text.value.slice(0, caret);
  const sep = Math.max(before.lastIndexOf(' '), before.lastIndexOf('\n'), before.lastIndexOf('\t'), before.lastIndexOf('　'));
  const tokenStart = sep + 1;
  const token = before.slice(tokenStart);
  if (token.startsWith('@')) {
    setHint({ kind: 'at', start: tokenStart, query: token.slice(1) });
    return;
  }
  // 命令名里不含 /,所以 /a/b 这种路径不会被当指令
  if (token.startsWith('/') && !token.slice(1).includes('/')) {
    setHint({ kind: 'slash', start: tokenStart, query: token.slice(1) });
    return;
  }
  closeHint();
};

const setCaret = (pos: number): void => {
  const ta = taRef.value;
  if (!ta) return;
  ta.focus();
  ta.setSelectionRange(pos, pos);
  syncHint();
};

/** @ 选中的条目交给既有附件链路(与拖放同一入口):只带原绝对路径,不复制、不预读 */
const addReferencedPath = async (rel: string): Promise<void> => {
  const root = (wsFiles.value?.root || '').replace(/[\\/]+$/, '');
  if (!root) return;
  const clean = rel.replace(/\/+$/, '');
  if (!clean) return;
  const abs = `${root}\\${clean.replace(/\//g, '\\')}`;
  try {
    await props.onDropPaths([abs]);
  } catch {
    /* 父组件已提示失败原因 */
  }
  flashComposer();
};

/** 选中当前高亮的候选 */
const pickHint = (index: number): void => {
  const h = hint.value;
  if (!h) return;
  const ta = taRef.value;
  const caret = ta?.selectionStart ?? text.value.length;
  // 触发符在光标之后(浮层开着时光标被挪回前面):语义不明确,直接收起
  if (caret < h.start) {
    closeHint();
    return;
  }
  const head = text.value.slice(0, h.start);
  const tail = text.value.slice(caret);
  if (h.kind === 'slash') {
    const cmd = filterSlashCommands(h.query)[index];
    if (!cmd) {
      closeHint();
      return;
    }
    // 提示词替换掉「/命令名」:放进输入框而不是直接发送,用户可以再补一句要求
    text.value = head + cmd.prompt + tail;
    closeHint();
    void nextTick(() => setCaret(head.length + cmd.prompt.length));
    return;
  }
  const item = hintItems.value[index];
  if (!item) {
    closeHint();
    return;
  }
  text.value = head + tail;
  closeHint();
  void nextTick(() => setCaret(head.length));
  void addReferencedPath(item.label);
};

/** 浮层打开时消费方向键 / 确认键 / Esc;返回 true 表示这次按键已被浮层吃掉 */
const hintKeyDown = (e: KeyboardEvent): boolean => {
  if (!hint.value) return false;
  const count = hintItems.value.length;
  if (e.key === 'Escape') {
    closeHint();
    return true;
  }
  if (count === 0) {
    // 没有候选(还在读 / 没有匹配):Enter 仍应正常发送消息,只吞上下键
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') return true;
    return false;
  }
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    const step = e.key === 'ArrowDown' ? 1 : -1;
    hintIndex.value = (hintIndex.value + step + count) % count;
    return true;
  }
  if (e.key === 'Enter' || e.key === 'Tab') {
    // Shift+Enter 等换行组合不抢(用户明显想换行)
    if (e.key === 'Tab' || (!e.ctrlKey && !e.shiftKey && !e.altKey)) {
      pickHint(hintIndex.value);
      return true;
    }
  }
  return false;
};

defineExpose({ focusInput });

/** 输入法组合中(拼音候选框弹出):此时派发的 Enter 是「上屏选词」,不是发送。
 *  不能用 Vue 的 v-model 组合保护(输入框是手写 :value + @input),只能自己记标记;
 *  部分输入法在 compositionend 之后才派发 Enter,所以 keydown 与 submit 两处都要兜。 */
let composing = false;
const onCompositionStart = () => {
  composing = true;
};
const onCompositionEnd = (e: Event) => {
  composing = false;
  /* 组合结束再收口一次:某些输入法在 compositionend 之后才把最终文本写进 value */
  text.value = (e.target as HTMLTextAreaElement).value;
  // 拼音上屏后才算真正输入,此时再决定要不要弹候选浮层
  syncHint();
};

const submit = () => {
  if (composing) return; // 组合期间(或刚结束还没收到最终文本)不发送
  if (!trimmed.value) return;
  closeHint();
  props.onSend(trimmed.value);
  text.value = '';
};

/** 按发送快捷键模式判断 Enter 是否触发发送;换行键始终是其余两个修饰键组合 */
const isSendEnter = (e: KeyboardEvent) => {
  const { ctrlKey, shiftKey } = e;
  if (props.sendShortcut === 'ctrl') return ctrlKey && !shiftKey;
  if (props.sendShortcut === 'shift') return !ctrlKey && shiftKey;
  return !ctrlKey && !shiftKey; // enter:裸回车发送
};

const sendHintText = computed(
  () =>
    props.sendShortcut === 'enter'
      ? 'Enter 发送 · Ctrl+Enter / Shift+Enter 换行'
      : props.sendShortcut === 'ctrl'
        ? 'Ctrl+Enter 发送 · Enter / Shift+Enter 换行'
        : 'Shift+Enter 发送 · Enter / Ctrl+Enter 换行'
);

/** 输入框右下角提示:回复中说明「按钮此刻是停止,输入内容后变成排队发送」 */
const hintText = computed(() =>
  props.streaming ? '回复中 · 输入内容后发送将排队 · 空输入时按钮为停止' : sendHintText.value
);

const onKeyDown = (e: KeyboardEvent) => {
  /* 输入法组合期间的 Enter(keyCode 229 / isComposing)是选词键:
   * 既不能 preventDefault(会拦下候选上屏),更不能把未上屏的拼音当消息发出去 */
  if (e.isComposing || e.keyCode === 229) return;
  /* 候选浮层打开时优先喂给浮层:↑↓ 移动、Enter/Tab 选中、Esc 收起。
   * 否则 Enter 会直接把「/init」这种半截文本当消息发出去。 */
  if (hintKeyDown(e)) {
    e.preventDefault();
    return;
  }
  if (e.key === 'Enter' && isSendEnter(e)) {
    e.preventDefault();
    submit();
  }
};

/** 输入事件:更新正文并重算候选浮层(在以 @ / 触发符开头的 token 里才算) */
const onInput = (e: Event) => {
  text.value = (e.target as HTMLTextAreaElement).value;
  syncHint();
};

/* ============ 输入区右键菜单(剪切 / 复制 / 粘贴) ============
 * 替换 WebView2 默认右键菜单。菜单项执行时 textarea 已经失焦、浏览器原生选区
 * 也可能被清掉,所以右键的那一刻就把选区记下来,执行前先恢复焦点与选区,
 * 再用 execCommand 走浏览器自带的编辑命令(保留撤销栈,并照常派发 input 事件
 * 让 v-model 与自动增高跟上)。粘贴只处理纯文本;图片/视频粘贴仍走 Ctrl+V。 */
const ctxOpen = ref(false);
const ctxX = ref(0);
const ctxY = ref(0);
/** 右键时输入框内的选区(用于判断剪切/复制是否可用,以及执行前恢复) */
const selStart = ref(0);
const selEnd = ref(0);
const hasSelection = computed(() => selEnd.value > selStart.value);

const onTextContextMenu = (e: MouseEvent) => {
  const ta = taRef.value;
  if (!ta) return;
  e.preventDefault();
  ta.focus();
  selStart.value = ta.selectionStart ?? 0;
  selEnd.value = ta.selectionEnd ?? 0;
  ctxX.value = e.clientX;
  ctxY.value = e.clientY;
  ctxOpen.value = true;
};

/** 恢复焦点与右键时记录的选区(菜单点击后 textarea 已失焦,不恢复则命令作用在空选区上) */
const restoreSelection = (): HTMLTextAreaElement | null => {
  const ta = taRef.value;
  if (!ta) return null;
  ta.focus();
  ta.setSelectionRange(selStart.value, selEnd.value);
  return ta;
};

const menuCutOrCopy = (cut: boolean) => {
  const ta = restoreSelection();
  if (!ta) return;
  // 失败说明当前环境不允许该命令:保持原状,不静默改内容
  document.execCommand(cut ? 'cut' : 'copy');
};

const menuPaste = async () => {
  /* 剪贴板里是文件/文件夹 → 作为附件处理(与 Ctrl+V 走同一条宿主剪贴板读取) */
  try {
    if (await props.onPasteFiles()) return;
  } catch {
    /* 宿主不可用(浏览器预览):继续按纯文本粘贴 */
  }
  let raw = '';
  try {
    raw = await navigator.clipboard.readText();
  } catch {
    // 剪贴板不可读(无权限或非文本内容):与浏览器默认行为一致,静默忽略
    return;
  }
  if (!raw) return;
  // 菜单粘贴与 Ctrl+V 同口径:大段文本落盘成文件,不插进输入框
  if (isLargePastedText(raw)) {
    await props.onPasteText(raw);
    flashComposer();
    return;
  }
  const ta = restoreSelection();
  if (!ta) return;
  if (!document.execCommand('insertText', false, raw)) {
    // 兜底:手动拼接(失去撤销栈,但粘贴不丢)
    const start = ta.selectionStart ?? text.value.length;
    const end = ta.selectionEnd ?? start;
    text.value = text.value.slice(0, start) + raw + text.value.slice(end);
    await nextTick();
    const caret = start + raw.length;
    ta.setSelectionRange(caret, caret);
  }
};

const ctxItems = computed<ContextMenuItem[]>(() => [
  { key: 'cut', label: '剪切', disabled: !hasSelection.value, onSelect: () => menuCutOrCopy(true) },
  { key: 'copy', label: '复制', disabled: !hasSelection.value, onSelect: () => menuCutOrCopy(false) },
  { key: 'paste', label: '粘贴', onSelect: () => void menuPaste() },
]);

</script>

<template>
<div class="relative flex-none px-2 pb-2 pt-1.5">
  <!-- 附件托盘:浮在输入区顶部分割线之上(绝对定位,不挤压布局),按用户添加顺序横排。
       固定单行:放不下的条目折叠成末尾「+N」,点击弹出浮层看全部(R3)。
       每项只有「图标 + 名字」,hover 高亮并浮出移除按钮。 -->
  <div v-if="attachItems.length" ref="trayEl" class="attach-tray">
    <div
      v-for="(it, i) in visibleItems"
      :key="it.path"
      :ref="(el) => setChipEl(el, i)"
      class="attach-chip"
      :class="`attach-chip-${it.kind}`"
      :title="it.path"
      @mouseenter="showPreview(it, $event)"
      @mouseleave="hidePreview"
    >
      <ImageIcon v-if="it.kind === 'image'" class="attach-chip-icon" />
      <VideoIcon v-else-if="it.kind === 'video'" class="attach-chip-icon" />
      <FolderIcon v-else-if="it.kind === 'dir'" class="attach-chip-icon" />
      <FileIcon v-else class="attach-chip-icon" />
      <span class="attach-chip-name">{{ it.shortName }}</span>
      <button
        class="attach-chip-x"
        :title="`移除 ${it.name}`"
        :aria-label="`移除 ${it.name}`"
        @click.stop="removeItem(it)"
      >
        ×
      </button>
    </div>
    <!-- 溢出部分折叠成「+N」(N=被折叠的条目数),点击弹出浮层列出全部附件 -->
    <button
      v-if="hiddenCount > 0"
      class="attach-more"
      :title="`还有 ${hiddenCount} 个附件`"
      :aria-label="`还有 ${hiddenCount} 个附件`"
      @mouseenter="hidePreview"
      @click.stop="toggleOverflow"
    >
      +{{ hiddenCount }}
    </button>
  </div>
  <!-- 溢出浮层:列出全部附件(含已折叠的),同样可 hover 预览、可移除 -->
  <div v-if="overflowOpen" class="attach-overflow" @mouseleave="closeOverflow">
    <div class="attach-overflow-title">全部附件 · {{ attachItems.length }}</div>
    <div
      v-for="it in attachItems"
      :key="it.path"
      class="attach-chip attach-chip-block"
      :class="`attach-chip-${it.kind}`"
      :title="it.path"
      @mouseenter="showPreview(it, $event, 'side')"
      @mouseleave="hidePreview"
    >
      <ImageIcon v-if="it.kind === 'image'" class="attach-chip-icon" />
      <VideoIcon v-else-if="it.kind === 'video'" class="attach-chip-icon" />
      <FolderIcon v-else-if="it.kind === 'dir'" class="attach-chip-icon" />
      <FileIcon v-else class="attach-chip-icon" />
      <span class="attach-chip-name">{{ it.name }}</span>
      <button
        class="attach-chip-x"
        :title="`移除 ${it.name}`"
        :aria-label="`移除 ${it.name}`"
        @click.stop="removeItem(it)"
      >
        ×
      </button>
    </div>
  </div>
  <!-- 托盘悬浮预览:固定在条目正上方,只读、不拦截鼠标 -->
  <div
    v-if="preview"
    class="attach-preview"
    :class="{ 'attach-preview-side': preview.anchor === 'side' }"
    :style="{ left: `${preview.left}px`, top: `${preview.top}px` }"
  >
    <img
      v-if="preview.item.kind === 'image' && preview.item.thumb"
      :src="preview.item.thumb"
      :alt="preview.item.name"
      class="attach-preview-media"
    />
    <img
      v-else-if="preview.item.kind === 'video' && preview.item.thumb"
      :src="preview.item.thumb"
      :alt="preview.item.name"
      class="attach-preview-media"
    />
    <pre v-else-if="preview.text" class="attach-preview-text">{{ preview.text }}</pre>
    <div v-else class="attach-preview-info">
      {{ preview.loading ? '读取中…' : preview.info || '无预览' }}
    </div>
    <div class="attach-preview-foot">
      <span class="attach-preview-name">{{ preview.item.name }}</span>
      <span v-if="preview.item.kind === 'image'" class="attach-preview-tag">图片</span>
      <span v-else-if="preview.item.kind === 'video'" class="attach-preview-tag">
        {{ (preview.item.durationSec ?? 0) > 0 ? `${(preview.item.durationSec ?? 0).toFixed(1)}s` : '视频' }}
      </span>
      <span v-else-if="preview.item.kind === 'dir'" class="attach-preview-tag">文件夹</span>
      <span v-else-if="preview.truncated" class="attach-preview-tag">已截断</span>
    </div>
  </div>
  <!-- 输入面板:正文与底部按钮同处一个圆角面板内(参照 ChatGPT / Claude 的 composer)。
       下排从左到右:添加附件、自动批准 …… 右对齐:对话导航、模型、思考程度、发送。 -->
  <div
    ref="boxRef"
    class="relative flex flex-col gap-1.5 bg-sidebar border border-border rounded-xl px-2.5 pt-2 pb-1.5 transition-[border-color] focus-within:border-status"
    :class="{ 'composer-drop-hot': dropHot, 'composer-drop-flash': dropFlash }"
    @dragenter="onDragOver"
    @dragover="onDragOver"
    @dragleave="onDragLeave"
    @drop="onDropLocal"
  >
    <!-- 拖拽悬停提示:不拦截拖放事件(pointer-events: none) -->
    <div v-if="dropHot" class="composer-drop-veil">松开即可添加:图片作为附件,文件与文件夹插入路径</div>
    <div class="relative flex-1 min-w-0 flex">
      <textarea ref="taRef" rows="2" placeholder="和 Felix 聊聊想法,或粘贴一段文字让它帮你润色…(输入 / 选指令,@ 引用工作区文件)" class="flex-1 min-w-0 resize-none bg-transparent border-none outline-none text-sm leading-normal max-h-57 overflow-y-auto overscroll-contain py-0.5 placeholder:text-text-secondary" :value="text" @input="onInput" @keydown="onKeyDown" @keyup="syncHint" @click="syncHint" @compositionstart="onCompositionStart" @compositionend="onCompositionEnd" @paste="onPaste" @contextmenu="onTextContextMenu" />
      <span class="absolute right-1.5 top-1.5 text-[10px] tracking-[0.02em] text-text-secondary pointer-events-none whitespace-nowrap bg-[linear-gradient(90deg,transparent_0%,var(--sidebar)_45%)] pl-3.5 transition-opacity" :class="text ? 'opacity-0' : 'opacity-100'">{{ hintText }}</span>
    </div>
    <!-- 下排工具条:按钮一律无边框小控件,视觉上收进面板里(不再各自套一张卡片)。
         左组=附件/自动批准,右组=对话导航/模型/思考程度/发送;空间不足时右组整体换到第二行并右对齐。 -->
    <div class="flex flex-wrap items-center gap-1 text-[11px] tracking-[0.02em] text-text-secondary">
      <div class="flex min-w-0 items-center gap-1">
      <div ref="attachWrapRef" class="relative flex-none">
        <button
          class="flex-none w-6 h-6 rounded-md border flex items-center justify-center transition-colors hover:bg-hover-overlay hover:text-text"
          :class="attachMenu ? 'border-text-secondary bg-hover-overlay text-text' : 'border-border text-text'"
          title="添加附件:图片 / 视频 / 任意文件,或文件夹"
          aria-label="添加附件"
          aria-haspopup="menu"
          :aria-expanded="attachMenu"
          @click="toggleAttachMenu"
        >
          <AttachIcon />
        </button>
        <div
          v-if="attachMenu"
          class="absolute left-0 bottom-full mb-1 z-40 w-52 rounded border border-border bg-default shadow-lg p-1"
          role="menu"
        >
          <button
            class="w-full text-left px-2 py-1.5 rounded text-[11px] tracking-[0.02em] text-text hover:bg-hover-overlay"
            role="menuitem"
            @click="chooseAttach('files')"
          >
            图片 / 视频 / 文件
          </button>
          <button
            class="w-full text-left px-2 py-1.5 rounded text-[11px] tracking-[0.02em] text-text hover:bg-hover-overlay"
            role="menuitem"
            @click="chooseAttach('folder')"
          >
            文件夹
          </button>
        </div>
      </div>
      <label
        class="inline-flex flex-none items-center gap-1.5 h-6 px-1.75 rounded border cursor-pointer select-none text-[11px] tracking-[0.02em] transition-colors"
        :class="autoApprove ? 'border-status text-status' : 'border-border text-text hover:bg-hover-overlay hover:text-text'"
        :title="autoApprove ? '已开启(仅当前对话):自动同意所有审批项,AI 提问 5 分钟后自动跳过。点击取消' : '开启后自动同意所有审批项(工具授权自动允许、循环检测自动继续),AI 提问 5 分钟后自动跳过(仅当前对话)'"
      >
        <input
          type="checkbox"
          class="flex-none w-3 h-3 m-0 cursor-pointer"
          style="accent-color: var(--status)"
          :checked="autoApprove"
          @change="onAutoApproveChange(($event.target as HTMLInputElement).checked)"
          aria-label="自动批准"
        />
        自动批准
      </label>
      </div>
      <div class="ml-auto flex min-w-0 items-center gap-1">
      <button class="inline-flex flex-none items-center gap-1 h-6 px-1.75 rounded border border-border text-[11px] tracking-[0.02em] text-text transition-colors hover:bg-button-hover hover:text-text-button-hover" title="查看对话记录,点击跳转到对应消息" aria-label="对话导航" @click="onToggleNav">
        <NavIcon />
        对话导航
      </button>
      <!-- 模型:宽度固定(长名字省略),避免切换模型时整排按钮左右乱窜 -->
      <span class="relative inline-flex flex-none items-center" :title="`切换模型(当前:${model || '未配置'})`">
        <select class="appearance-none font-[inherit] w-[124px] text-[11px] tracking-[0.02em] text-text bg-default border border-border rounded h-6 pl-2 pr-5.5 cursor-pointer transition-[border-color] hover:border-text-secondary focus-visible:outline focus-visible:outline-status" :value="model" @change="onModelChange(($event.target as HTMLSelectElement).value)" aria-label="选择模型">
          <option v-if="modelOptions.length === 0" value="" disabled>
            未配置模型,请到设置添加
          </option>
          <option v-for="m in modelOptions" :key="m" :value="m">
            {{ m }}
          </option>
        </select>
        <ChevronDownIcon class="absolute right-1.75 top-1/2 -translate-y-1/2 pointer-events-none text-text-secondary" />
      </span>
      <!-- 思考档位:下拉框(可选档位/措辞由当前模型能力决定,见 thinkingOptions)。
           样式与左侧「模型」下拉同源,避免两种控件风格混排;改由选项文案自解释(「思考程度: 中」/「关闭思考」,见 thinkDisplay)。
            宽度按最长文案固定,避免切换档位时控件宽度跳动 -->
      <span class="relative inline-flex flex-none items-center" :title="thinkingTitle">
        <select
          class="appearance-none font-[inherit] w-[104px] text-[11px] tracking-[0.02em] text-text bg-default border border-border rounded h-6 pl-2 pr-5.5 cursor-pointer transition-[border-color] hover:border-text-secondary focus-visible:outline focus-visible:outline-status"
          :value="thinking"
          aria-label="思考程度"
          @change="onThinkingChange(($event.target as HTMLSelectElement).value as ThinkingLevel)"
        >
          <option v-for="o in thinkingOptions" :key="o.value" :value="o.value" :title="optionTitle(o)">
            {{ thinkDisplay(o) }}
          </option>
        </select>
        <ChevronDownIcon class="absolute right-1.75 top-1/2 -translate-y-1/2 pointer-events-none text-text-secondary" />
      </span>
      <!-- 同一个位置只有一个按钮,按「输入框是否有内容 + 是否正在接收回复」切换三态:
       *   有内容 + 空闲    → 发送(主色,不呼吸)
       *   有内容 + 接收中  → 排队发送(主色,呼吸)本轮不被打断,消息入队等本轮结束自动发出
       *   无内容 + 接收中  → 停止(错误红,呼吸)已生成的内容保留 -->
      <div class="flex-none flex items-center">
        <button
          v-if="streaming && !trimmed"
          class="composer-busy composer-busy-stop flex-none w-7 h-7 rounded-md bg-error text-white flex items-center justify-center transition-[opacity,scale] hover:opacity-90 active:scale-95"
          aria-label="停止生成"
          title="停止生成(已生成的内容保留)"
          @click="onStop()"
        >
          <StopIcon />
        </button>
        <button
          v-else
          class="flex-none w-7 h-7 rounded-md bg-status text-white flex items-center justify-center transition-[opacity,scale] hover:opacity-90 active:scale-95 disabled:opacity-50 disabled:cursor-not-allowed"
          :class="{ 'composer-busy composer-busy-send': streaming }"
          :aria-label="streaming ? '排队发送' : '发送消息'"
          :title="streaming ? '排队发送:本轮回复全部结束后自动发送这条消息' : '发送'"
          :disabled="!trimmed"
          @click="submit()"
        >
          <SendIcon />
        </button>
      </div>
      </div>
    </div>
    <!-- 候选浮层(输入区上方):`/` 选指令、`@` 引用工作区文件 -->
    <ComposerHints
      v-if="hint"
      :items="hintItems"
      :active-index="hintIndex"
      :empty-text="hintEmptyText"
      :hint="hintFoot"
      @pick="pickHint"
      @hover="(i: number) => (hintIndex = i)"
    />
  </div>
  <!-- 输入区右键菜单:剪切 / 复制 / 粘贴(替换 WebView2 默认菜单) -->
  <ContextMenu :open="ctxOpen" :x="ctxX" :y="ctxY" :items="ctxItems" @close="ctxOpen = false" />
</div>
</template>
