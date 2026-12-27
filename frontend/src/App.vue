<script setup lang="ts">
/* App 根组件(React App.tsx 的 Vue 版,渐进迁移):
 * - 布局分支:TopBar / Sidebar / StatusBar / Toast 与会话管理
 * - 本分支(对话主流程):ChatPane 接入,sendPrompt 流式核心全部迁入
 * - 弹窗(Settings/上下文/历史)在后续功能分支接入 */
import { provide, ref, computed, watch, watchEffect, onMounted, onBeforeUnmount, nextTick, defineAsyncComponent, type Ref } from 'vue';
import TopBar from './components/TopBar.vue';
import Sidebar from './components/Sidebar.vue';
import ChatPane from './components/ChatPane.vue';
import StatusBar from './components/StatusBar.vue';
import Toast from './components/Toast.vue';
import TextPreviewDialog from './components/TextPreview.vue';
import SearchOverlay, { type SearchHit } from './components/SearchOverlay.vue';
import { CloseIcon } from './components/icons';
import type { ToolAsk } from './components/ToolAskBar.vue';
import type { FormAsk } from './components/FormPanel.vue';
import { useChatStore } from './composables/useChatStore';
import { useLocalStorage } from './composables/useLocalStorage';
import { useConversations } from './composables/useConversations';
import { useFormAutoSkip } from './composables/useFormAutoSkip';
import { useSearch } from './composables/useSearch';
import { createStreamPlayer } from './composables/useStreamPlayer';
import { useSendQueue } from './composables/useSendQueue';
import { pruneImageThumbs } from './composables/useImageThumbs';
import { useWorkspaceOpeners } from './composables/useWorkspaceOpeners';
import { useAttachments } from './composables/useAttachments';
import { useBgTasks } from './composables/useBgTasks';
import { usePlanTasks } from './composables/usePlanTasks';
import { useUiDialogs } from './composables/useUiDialogs';
import { normalizeSettings, useSettings } from './composables/useSettings';
import { fontCss } from './utils/fonts';
import { writeThemeMirror } from './utils/theme';
import { nowTime, short, uid } from './utils/ids';
import { applyToolLabelSets, toolLabel } from './utils/toolNames';
import { outputLimitFor, resolveContextLimit } from './utils/context';
import { replyElapsedMs } from './utils/duration';
import { messagesForDisk } from './utils/diskMessages';
import { buildAiPlaceholder, buildStreamPayload, buildUserMessage } from './utils/streamPayload';
import { COMPACT_TOOL } from './streamModel';
import { avgSpeed, SPEED_FALLBACK } from './utils/speed';
import { baseNameOf, isTempWorkspace } from './utils/workspace';
import { playAuthSound, playFormSound, playDoneSound } from './utils/notification';
import { perfMark, startPerfProbe } from './utils/perfProbe';

import type {
  ChatMessage,
  CollabUsage,
  CompactRunState,
  Conversation,
  GuideNote,
  HistoryMode,
  MobileWebStatus,
  PathInspect,
  PickedFile,
  PickedImage,
  PromptInfo,
  ReplyStats,
  Settings,
  TextPreview,
  ThinkingCaps,
  ThinkingLevel,
} from './types';
import { THINKING_LEVELS, normalizeThinking } from './types';
import type {
  WailsChatMessage,
  WailsCloseConfirmEvent,
  WailsCompactProgress,
  WailsMCPStatus,
  WailsStreamEvent,
} from './wails.d';

/* 弹窗组件懒加载(首屏不下载,打开时才拉取):
 * SettingsModal 仅在打开时渲染,拆成独立 chunk 可显著
 * 减少首屏 JS 解析量。 */
const SettingsModal = defineAsyncComponent(() => import('./components/SettingsModal.vue'));
/** 编辑回复内容弹层(懒加载:只在点「编辑」时才加载/挂载) */
const EditMessageModal = defineAsyncComponent(() => import('./components/EditMessageModal.vue'));

const SIDEBAR_KEY = 'wrc-sidebar-w';
const SIDEBAR_COLLAPSED_KEY = 'wrc-sidebar-collapsed';
/** 历史对话栏展示模式(列表/分组);首次使用默认「分组」 */
const HISTORY_MODE_KEY = 'wrc-history-mode';
const MIN_W = 220;
const MAX_W = 400;

/* ---------- 持久化状态 ---------- */
const { chat, setChat, restored: chatRestored, lastActiveId, flushNow } = useChatStore();
const [sidebarW, setSidebarW] = useLocalStorage<number>(SIDEBAR_KEY, 280);
const [sidebarCollapsed, setSidebarCollapsed] = useLocalStorage<boolean>(SIDEBAR_COLLAPSED_KEY, false);
const [historyMode, setHistoryMode] = useLocalStorage<HistoryMode>(HISTORY_MODE_KEY, 'group');
/** 临时工作区根目录(Go 端返回):分组模式据此区分「临时对话」与「用户打开的项目」 */
const workspaceRoot = ref('');
const UpdateMobileWeb = (enabled: boolean): Promise<MobileWebStatus> =>
  window.go?.main?.App?.UpdateMobileWeb(enabled) ?? Promise.reject(new Error('请在 Felix 桌面端启用移动访问'));
/** 手机局域网访问当前状态(设置里重开弹窗时回显用;服务没开时 urls 为空) */
const GetMobileWebStatus = (): Promise<MobileWebStatus> =>
  window.go?.main?.App?.GetMobileWebStatus() ?? Promise.resolve({ urls: [], warning: '' });
/** 再次尝试放行防火墙(不换口令) */
const RetryMobileWebFirewall = (): Promise<MobileWebStatus> =>
  window.go?.main?.App?.RetryMobileWebFirewall() ?? Promise.resolve({ urls: [], warning: '' });

/* ---------- 设置(状态、归一化与持久化见 composables/useSettings) ---------- */
const { settings, settingsOpen, settingsLoaded, persistSettings } = useSettings({
  onSaveError: (msg) => toastMsg(msg),
});

/* ---------- 模型(对话级) ----------
 * 模型选择只属于当前对话:每个对话各自记住自己用的模型(Conversation.model),
 * 切换对话即切换模型,互不影响。未设置过的对话跟随设置里的「默认对话模型」。
 * 早先是全局的单个 localStorage 键,导致在任一对话里切模型会把所有对话一起改掉。 */
/** 模型下拉选项 = 设置中的模型列表(过滤空项,避免空白选项) */
const modelOptions = computed(() => settings.value.models.filter((m) => m && m.trim()));
/** 某对话实际使用的模型:对话自己指定的模型若已不在设置列表里,回退到默认模型。
 *  发请求必须按**目标对话**取(见 sendPrompt 的 reqModel):排队出队、后台对话的
 *  「继续/重新生成」都可能在另一个对话是激活状态时发起,拿激活对话的模型就把模型串了。 */
const modelForConv = (convId: string | null | undefined): string => {
  const own = chat.value.conversations.find((c) => c.id === convId)?.model;
  const def = settings.value.defaultModel || modelOptions.value[0] || '';
  if (own && (modelOptions.value.length === 0 || modelOptions.value.includes(own))) return own;
  return def;
};
/** 当前是否处于「新会话还没真正建出对话」(启动默认新会话:activeId 为空或已失效)。
 *  这种状态下用户改模型/思考强度/自动批准只记在 pendingConv 里,等首条消息发出、
 *  对话真正创建时一并带上:不能为了记住一次下拉选择就凭空造出一条空对话
 *  (那还会让输入区的 draftKey 从 '' 变成新 id,把用户刚打进去的半句话清空)。 */
const pendingNewConv = (): boolean => {
  const id = chat.value.activeId;
  return !id || !chat.value.conversations.some((c) => c.id === id);
};
/** 待建新会话上已选好的属性(model/thinking/autoApprove;仅 pendingNewConv() 时有效) */
const pendingConv = ref<Partial<Conversation>>({});
/** 建出对话时取走 pendingConv 并清空(并进 makeConv 的 extra) */
const takePendingConv = (): Partial<Conversation> => {
  const p = pendingConv.value;
  pendingConv.value = {};
  return p;
};
/** 当前对话实际使用的模型(模型下拉显示用):待建新会话读 pendingConv 里的选择 */
const model = computed<string>(() => {
  if (pendingNewConv()) {
    const own = pendingConv.value.model;
    if (own && (modelOptions.value.length === 0 || modelOptions.value.includes(own))) return own;
  }
  return modelForConv(chat.value.activeId);
});

/* ---------- 瞬态状态 ---------- */
/* toast / 文本预览 / exe 确认 / 关闭确认由 useUiDialogs 提供,见下方实例化 */
/** 上下文预算口径(Go 引擎每轮下发;状态栏据此画与后端一致的阈值刻度)。按对话存:
 *  并发对话每一轮都会下发,只存一个值会被后到的那条盖掉。 */
const ctxBudgets = ref<Record<string, any>>({});

/* ---------- 压缩运行态(按对话) ----------
 * 两路来源汇到同一份:
 *   - 自动压缩:引擎在工具循环里发起,chat:stream 推送那张虚拟工具卡片
 *     (tool_begin / tool_progress / tool_result,tool = compact_context);
 *   - 手动压缩:上下文面板按钮,后端推独立 topic compact:progress(它没有请求流)。
 * 必须放在 App 层:面板一关就卸载,压缩却还在请求 —— 状态跟着面板一起消失
 * 就是用户报的「完全黑箱」。状态栏与面板都读这一份。 */
const compactRuns = ref<Record<string, CompactRunState>>({});
const emptyCompactRun = (convId: string): CompactRunState => ({
  convId,
  source: 'manual',
  phase: '',
  text: '',
  done: 0,
  total: 0,
  startedAt: Date.now(),
  finished: false,
  canceled: false,
  error: '',
  result: '',
  summary: '',
  coveredCount: 0,
  removed: 0,
  durationMs: 0,
  logs: [] as { at: number; text: string }[],
});
const patchCompactRun = (convId: string, patch: Partial<CompactRunState>): void => {
  if (!convId) return;
  compactRuns.value = {
    ...compactRuns.value,
    [convId]: { ...(compactRuns.value[convId] || emptyCompactRun(convId)), ...patch },
  };
};
/** 当前对话的压缩运行态(状态栏常驻显示与面板过程视图共用) */
const activeCompactRun = computed<CompactRunState | null>(() =>
  activeId.value ? compactRuns.value[activeId.value] || null : null
);
/** 停止当前对话的手动压缩(自动压缩跟随本轮回复:用停止回复来中断) */
const cancelCompact = async (): Promise<void> => {
  const convId = activeId.value;
  const api = window.go?.main?.App;
  if (!convId || !api?.CancelCompact) return;
  try {
    await api.CancelCompact(convId);
  } catch {
    /* 没有运行中的压缩(刚好结束):无需提示 */
  }
};
/* 输入区附件(状态、顺序表、按对话草稿、三类入口)全部委托给 composables/useAttachments,见下方实例化 */
/* 瞬态 UI 状态(toast/预览层/两个确认框):业务无关、随时可丢弃,集中在一处 */
const {
  toast,
  toastSeq,
  textPreview,
  exeConfirmPath,
  closeConfirm,
  toastMsg,
  showTextPreview,
  closeTextPreview,
  askExeConfirm,
  closeExeConfirm,
  showCloseConfirm,
  closeCloseConfirm,
  confirmCloseAnyway,
} = useUiDialogs({
  /* 用户点「仍然关闭」后、放行退出前:把还在流式回复的对话强制落盘一次。
   * 流式期间不自动写盘(见 useChatStore),不写这一次,重启后只剩索引里的空对话 ——
   * 用户刚发的消息与已生成的部分回复会一起消失。 */
  beforeQuit: () => flushNow({ force: true }),
});

/* 附件草稿按对话隔离(正文草稿在 Composer 内按同样的 convId 各自保存):切对话时把当前附件
 * 存进旧对话的槽,切回时恢复,避免 A 的附件被发到 B、A 的草稿丢失。实现见 useAttachments。 */
const {
  pickedImages,
  pickedFiles,
  attachOrder,
  setLimit: setAttachLimit,
  saveAttachDraft,
  dropAttachDraft,
  restoreAttachDraft,
  clearAttachments,
  removePickedFile,
  removePickedImage,
  pickAttachments,
  addPastedImages,
  handleDroppedPaths,
  pasteClipboardFiles,
  attachPastedText,
} = useAttachments({
  ensureConv: () => ensureActiveConv(),
  toast: (m) => toastMsg(m),
});
const dragging = ref(false);
/* 当前流式回复的渲染播放速率(字符/秒):发送前取该模型最近 3 条回复的平均输出速度 */
const streamRate = ref(SPEED_FALLBACK);
/* 流式速率读数按**对话**隔离(convId → 读数),不共用一个 ref:
 * 不同对话可以同时流式(见下面的 streamStops 并发支持),而播放器是往一个共享 ref 里写
 * 读数的 —— 两个对话同时跑时后写的那条会把前一条的读数整段覆盖,两个气泡看起来速度
 * 一模一样。每个对话各有自己的槽位,由 rateRefFor() 包成播放器要的 Ref<number>。
 *   tokRates     = 状态行「最近一分钟窗口速率」(token/秒)
 *   liveTokRates = 气泡右下角「当前速度」(本次请求累计平均;0 = 还没测到过) */
const tokRates = ref<Record<string, number>>({});
const liveTokRates = ref<Record<string, number>>({});

/** 把「按对话存的速率表」包成播放器接口要的 Ref<number>:读写只落到该对话自己的槽位 */
const rateRefFor = (map: Ref<Record<string, number>>, convId: string) =>
  computed<number>({
    get: () => map.value[convId] ?? 0,
    set: (v: number) => {
      map.value = { ...map.value, [convId]: v };
    },
  });
/* 各对话进行中的流式请求停止句柄(convId → stop)。并发支持:不同对话可同时流式,
 * 互不干扰;同一对话同一时刻只保留一个(新请求会先停旧的)。非响应式,仅在停止时读取。 */
const streamStops = new Map<string, () => void>();
/* 正在接收流式的对话 id 集合(响应式;done/error/stop 时移除)。
 * 与消息的 streaming 字段(接收+播放)不同,这里只表达「接收中」,
 * 与原 streamingActive 语义一致,供停止按钮/输入区按对话切换。 */
const streamingConvIds = ref<Set<string>>(new Set());

/** 各对话的「任务已完成、但你还没看」标记(历史栏据此显示完成标识;切到该对话即清除)。
 * 只放内存:重启后旧对话没必要再提醒「刚做完」。
 * 状态优先级见 SidebarConvItem:等待你操作 > 正在生成 > 已完成。 */
const doneConvIds = ref<Set<string>>(new Set());

/** 标记某对话任务已完成(当前正在看的对话不标记:用户就在里面,气泡已经看得到) */
const markConvDone = (convId: string) => {
  if (!convId || convId === chat.value.activeId) return;
  const next = new Set(doneConvIds.value);
  next.add(convId);
  doneConvIds.value = next;
};

/** 清除完成标识(用户切到该对话 / 该对话异常结束) */
const clearConvDone = (convId: string) => {
  if (!convId || !doneConvIds.value.has(convId)) return;
  const next = new Set(doneConvIds.value);
  next.delete(convId);
  doneConvIds.value = next;
};

/* 用户发送消息时给消息列表的显式对齐信号(把紧随其后的 AI 气泡对齐到视口顶部)。
 * 用显式信号而非「消息数组变长」推断:历史对话由后台异步批量加载,
 * 那种变长不该触发对齐(否则打开对话会被顶到第 2 条消息上)。 */
const alignTarget = ref<{ id: string; seq: number } | null>(null);
let alignSeq = 0;
const requestAlign = (id: string) => {
  alignTarget.value = { id, seq: ++alignSeq };
};

/* agent:工具权限确认 / ask_user 表单——按对话隔离(并发下多个对话可各自等待确认)。
 * key 为 convId;同一对话同一时刻至多一个 pending 确认(Go 端串行阻塞等待)。 */
const toolAsks = ref<Record<string, ToolAsk>>({});
const formAsks = ref<Record<string, FormAsk>>({});


const conversations = computed(() => chat.value.conversations);
const activeId = computed(() => chat.value.activeId);
const active = computed(() => conversations.value.find((c) => c.id === activeId.value) || null);
/** 当前对话的速率读数(气泡右下角 / 状态行显示用):按对话取,不会读到别的对话的读数 */
const activeTokRate = computed(() => tokRates.value[activeId.value ?? ''] ?? 0);
const activeLiveTokRate = computed(() => liveTokRates.value[activeId.value ?? ''] ?? 0);
/** 当前对话的上下文预算口径(状态栏阈值刻度用;同样按对话隔离开) */
const activeCtxBudget = computed(() => ctxBudgets.value[activeId.value ?? ''] ?? null);

/* 关窗/刷新:把正在流式回复的气泡耗时定格。
 * 不定格的话,重启后只能按「开始到现在」估算,把应用没运行的那段时间也算进耗时。
 * useChatStore 的 pagehide 落盘注册在前(它写的是定格前的值),所以这里改写后自己再落一次。 */
window.addEventListener('pagehide', () => {
  let dirty = false;
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) => {
      if (!c.messages.some((m) => m.streaming)) return c;
      dirty = true;
      return {
        ...c,
        messages: c.messages.map((m) =>
          m.streaming ? { ...m, elapsedMs: replyElapsedMs(m), startedAt: undefined } : m
        ),
      };
    }),
  }));
  /* 强制写盘:流式中的对话平时不落盘(见 useChatStore),关窗这一刻不写就整段丢 */
  if (dirty) void flushNow({ force: true });
});

/** 工作区名(顶栏品牌区与任务栏共用):
 *  - 临时工作区(应用自建的 %AppData%\Felix\workspace\<对话id>)→ 「临时对话」;
 *  - 用户手动打开的文件夹 / 转为永久对话的工作区 → 文件夹名(路径最后一段)。
 *  判定口径与历史栏分组模式一致(见 utils/workspace 的 isTempWorkspace)。 */
const workspaceName = computed(() => {
  const ws = (active.value?.workspace || '').trim();
  if (!ws || isTempWorkspace(ws, workspaceRoot.value)) return '临时对话';
  return baseNameOf(ws);
});
/** 窗口标题 = 顶栏文字 = 任务栏文字:「felix - <工作区名>」;没有激活对话时只有品牌名 */
const windowTitle = computed(() => (active.value ? `felix - ${workspaceName.value}` : 'felix'));
watchEffect(() => {
  window.runtime?.WindowSetTitle?.(windowTitle.value);
});

/** 当前激活对话是否正在接收流式回复(停止按钮/输入区据此切换为「停止」)。
 * 按对话隔离:切到别的对话即反映该对话的接收状态,互不影响。 */
const activeConvStreaming = computed(
  () => !!activeId.value && streamingConvIds.value.has(activeId.value)
);

/** 当前激活对话的待确认工具调用/表单(仅该对话显示,避免并发串对话) */
const activeToolAsk = computed<ToolAsk | null>(() =>
  activeId.value ? toolAsks.value[activeId.value] ?? null : null
);
const activeFormAsk = computed<FormAsk | null>(() =>
  activeId.value ? formAsks.value[activeId.value] ?? null : null
);

/** 当前对话表单的自动跳过剩余秒数(0 = 未开启倒计时,表单面板不显示倒计时) */
const activeFormCountdown = computed(() =>
  activeFormAsk.value ? formCountdowns.value[activeFormAsk.value.callId] ?? 0 : 0
);

/* 后台任务(命令工具 background:true 的长驻进程):状态栏的指示器与任务列表共用这一份轮询 */
const {
  tasks: bgTasks,
  runningCount: bgRunningCount,
  busyId: bgBusyId,
  error: bgError,
  kill: killBgTask,
} = useBgTasks(() => activeId.value || '');

/* 任务面板(工作区 plan.md):状态栏的入口与弹出的清单共用这一份轮询 */
const { plan } = usePlanTasks(() => activeId.value || '');

/** 等待用户操作的对话集合(工具授权确认 / ask_user 表单待回答),会话列表据此显示等待状态 */const waitingConvIds = computed(() => {
  const s = new Set<string>();
  for (const cid of Object.keys(toolAsks.value)) s.add(cid);
  for (const cid of Object.keys(formAsks.value)) s.add(cid);
  return s;
});

/** 切换对话后释放其它对话的附图缩略图缓存(R13):只保留当前对话消息里的附图与
 *  输入区已附件,其它对话的图下次再看时重新取,内存不随「看过多少带图消息」单调增长。 */
const pruneThumbsForActiveConv = (): void => {
  const keep: string[] = [];
  for (const m of active.value?.messages ?? []) {
    for (const img of m.images ?? []) keep.push(img.path);
  }
  for (const img of pickedImages.value) keep.push(img.path);
  pruneImageThumbs(keep);
};

/* 切到某个对话即视为已看到它的完成状态,清掉历史栏的完成标识(含新建/搜索跳转等所有切换路径);
 * 预算口径按对话隔离,切对话后旧对话的快照不再代表当前进度条。
 * 压缩运行态不清:压缩按对话隔离保存在 compactRuns 里,切走也继续在跑(状态栏照常显示)。 */
watch(activeId, (id, oldId) => {
  clearConvDone(id || '');
  /* 激活的是真实对话了:待建新会话期间攒下的选择(model/thinking/autoApprove)作废,
   * 不带去别的对话(真对话有它自己的字段) */
  if (!pendingNewConv() && Object.keys(pendingConv.value).length) pendingConv.value = {};
  /* 输入区附件按对话隔离:R32 —— 切走时把当前附件存进旧对话,切回时恢复目标对话的草稿。
   * 旧对话已经被删除(不在 conversations 里)就不必再存,避免草稿表残留。 */
  if (oldId && conversations.value.some((c) => c.id === oldId)) saveAttachDraft(oldId);
  restoreAttachDraft(id || '');
  /* 附图缩略图缓存按对话清理(R13):切换后只留当前对话还看得到的图(附件草稿已恢复,含在其中) */
  pruneThumbsForActiveConv();
});

/* ---------- 协同 agent(状态栏入口) ----------
 * 协同 agent 是主对话派出去、独立跑在后台的另一条对话,靠信箱与主对话收发消息。
 * 状态栏按钮只在「本对话有未销毁的协同 agent」时出现(没有就不占地方),
 * 数字是还在干活的个数(运行中 + 待命);面板自己拉详情。 */
const collabLive = ref(0);
const collabTotal = ref(0);
/** 主对话正在等待协同事件时的文案(空 = 没在等);状态栏据此打脉冲点 */
const collabWait = ref('');
/** 该对话全部协同 agent 的累计用量(含已销毁的):状态栏把总 token 与缓存命中率
 *  按「当前对话的总消耗」合并统计(用户明确要求),上下文占比与消息数不合并。
 *  取后端快照而不是累加事件:切到别的对话时 collab:progress 会被丢弃,累加会漏。 */
const collabUsage = ref<CollabUsage | null>(null);
/** 计数的刷新节流:运行中的活动行变化很频繁,400ms 内只拉一次 */
let collabRefreshAt = 0;
/** 快照请求的序号:只应用最新一次请求的结果(异步返回可能乱序,旧快照会盖掉新值) */
let collabReqSeq = 0;
async function refreshCollabCount(): Promise<void> {
  const convId = active.value?.id || '';
  const api = window.go?.main?.App;
  if (!convId || !api?.CollabList) {
    collabLive.value = 0;
    collabTotal.value = 0;
    collabWait.value = '';
    collabUsage.value = null;
    return;
  }
  const seq = ++collabReqSeq;
  try {
    const r = await api.CollabList(convId);
    if (seq !== collabReqSeq) return;
    const agents = (r.agents || []).filter((a) => a.status !== 'stopped');
    collabTotal.value = agents.length;
    collabLive.value = agents.filter((a) => a.status === 'running' || a.status === 'idle').length;
    collabWait.value = r.wait?.summary || '';
    collabUsage.value = r.usage ?? null;
  } catch {
    if (seq !== collabReqSeq) return;
    collabLive.value = 0;
    collabTotal.value = 0;
    collabWait.value = '';
    collabUsage.value = null;
  }
}
/* 后端每次协同状态/日志/消息变化都推 collab:progress:徽标据此跟着变(面板自己也会刷新)。
 * live 事件(正文尾部,400ms 一次)跳过:徽标只关心「有几个在干活」,
 * 为它每 400ms 拉一次带过程日志的快照太浪费。
 * wait 事件(主对话开始/结束阻塞等待)必须**当场应用且不吃节流**:它自带快照,
 * 而拉快照是异步的 —— 等待开始与结束紧挨着时,先发起的请求可能后返回,
 * 用旧值把新值覆盖掉(踩过:等待结束后脉冲点一直不消失)。
 * 用量与终态事件(usage / done / err / status)**一律不吃节流**:状态栏的总 token
 * 与缓存命中率按快照算(见 collabUsage),协同 agent 跑得快时(几秒就收工)
 * 节流会把最后一次刷新挡在用量写入之前,之后又没有事件 —— 数字会永久停在旧值。 */
const COLLAB_REFRESH_URGENT_LOG = new Set(['usage', 'done', 'err']);
window.runtime?.EventsOn?.('mobile:send', (ev: { convId?: string; prompt?: string }) => {
  if (!ev?.convId || !ev.prompt) return;
  if (!conversations.value.some((c) => c.id === ev.convId)) return;
  /* 手机入口复用桌面发送管线:流式事件、消息保存、排队与回复展示都保持同一行为。 */
  dispatchSend(ev.convId, ev.prompt, []);
});
window.runtime?.EventsOn?.(
  'collab:progress',
  (ev: { convId?: string; kind?: string; logKind?: string; wait?: { summary?: string } | null }) => {
    if (ev?.convId && ev.convId !== active.value?.id) return;
    if (ev?.kind === 'live') return;
    if (ev?.kind === 'wait') {
      collabWait.value = ev.wait?.summary || '';
      return;
    }
    const urgent = ev?.kind === 'status' || (ev?.kind === 'log' && COLLAB_REFRESH_URGENT_LOG.has(ev.logKind || ''));
    const now = Date.now();
    if (!urgent && now - collabRefreshAt < 400) return;
    collabRefreshAt = now;
    void refreshCollabCount();
  }
);
watch(activeId, () => void refreshCollabCount(), { immediate: true });

/** 当前对话的思考强度:对话未手动设置过时,跟随设置中的「新对话默认思考强度」。
 *  待建新会话(pendingNewConv)读 pendingConv 里选好的档位。 */
const convThinking = computed<ThinkingLevel>(() => {
  if (pendingNewConv()) return normalizeThinking(pendingConv.value.thinking) ?? settings.value.defaultThinking;
  return active.value ? normalizeThinking(active.value.thinking) ?? settings.value.defaultThinking : settings.value.defaultThinking;
});

/* ---------- 思考能力(按当前模型自适应) ---------- */
/* 可选档位由后端按模型给出:能关掉的模型才有「关闭思考」,只有开关的模型折叠成
 * 「开启思考」,纯推理模型固定一项。规则只在 Go 端定义一份,前端只负责渲染。 */
const thinkingCaps = ref<ThinkingCaps | null>(null);
/** 已查过的模型能力缓存(来回切模型不重复请求) */
const thinkingCapsCache = new Map<string, ThinkingCaps>();
/** 取任意模型的思考能力(输入区级联下拉要预览每个模型的档位,与当前模型共用同一份缓存) */
async function fetchThinkingCaps(name: string): Promise<ThinkingCaps | null> {
  if (!name) return null;
  const hit = thinkingCapsCache.get(name);
  if (hit) return hit;
  const fn = window.go?.main?.App?.ThinkingCaps;
  if (!fn) return null; // 纯浏览器预览:回退前端通用档位
  const res = await fn(name).catch(() => null);
  if (res) thinkingCapsCache.set(name, res);
  return res ?? null;
}
async function loadThinkingCaps(name: string): Promise<void> {
  if (!name) {
    thinkingCaps.value = null;
    return;
  }
  const hit = thinkingCapsCache.get(name);
  if (hit) {
    thinkingCaps.value = hit;
    return;
  }
  const res = await fetchThinkingCaps(name);
  if (!res) return;
  /* 等响应期间可能已经切了模型:只有仍是当前模型才落盘显示 */
  if (model.value === name) thinkingCaps.value = res;
}
watch(model, (m) => void loadThinkingCaps(m), { immediate: true });

/** 当前对话是否开启「自动批准」(仅当前对话生效,切换对话各自独立)。
 *  待建新会话读 pendingConv;没选过时与 makeConv 一致,取设置里的「自动批准模式」默认值 */
const activeAutoApprove = computed(() =>
  pendingNewConv()
    ? pendingConv.value.autoApprove ?? settings.value.autoApproveDefault === true
    : !!active.value?.autoApprove
);

/** 查询指定对话的「自动批准」开关(流式事件按事件所属对话判断,可能与当前激活对话不同) */
const convAutoApprove = (convId: string): boolean =>
  !!chat.value.conversations.find((c) => c.id === convId)?.autoApprove;

/* 模型下拉选项 = 设置中的模型列表(过滤空项,避免空白选项):定义见上方「模型(对话级)」 */

/* ---------- 启动时加载设置并应用 ---------- */
onMounted(() => {
  const go = window.go;
  /* 卡顿诊断埋点:常驻捕捉掉帧/长任务/事件循环延迟,异常才上报(见 utils/perfProbe.ts) */
  startPerfProbe({
    getContext: () => ({
      conv: activeId.value ?? undefined,
      msgs: active.value?.messages?.length ?? 0,
      streaming: streamingConvIds.value.size > 0,
    }),
    onManual: (summary) => toastMsg(summary),
  });
  /* 归因打点:真实日志里最早的那条长任务(227ms)发生在启动首屏,那时 msgs=0、
   * 还没有任何 mark 可对上。打一个 boot 让启动阶段的长任务至少能归到「启动渲染」。 */
  perfMark('boot');
  /* 关闭保护:宿主拦下关闭(有任务在跑)时推事件,这里弹确认框;事件只注册一次 */
  window.runtime?.EventsOn?.('app:close-confirm', (ev: WailsCloseConfirmEvent) => {
    showCloseConfirm({ streams: ev.streams, bgTasks: ev.bgTasks });
  });
  /* 手动压缩的进度(上下文面板按钮):它没有请求流(没有 requestId / 播放器),
   * 后端走独立 topic。全局只听一次 —— 面板关掉后压缩仍在跑,状态栏要继续显示,
   * 这正是之前「关掉面板就完全没进度」的根因。 */
  window.runtime?.EventsOn?.('compact:progress', (ev: WailsCompactProgress) => {
    if (!ev?.convId) return;
    /* 只带日志增量的事件:追加到现有列表,别用它覆盖阶段/文案
     * (整份快照由阶段事件与 CompactStatus 负责,这里只补新行) */
    if (ev.logAppend && !ev.finished) {
      const prev = compactRuns.value[ev.convId];
      if (ev.logs?.length) {
        patchCompactRun(ev.convId, {
          logs: [...(prev?.logs || []), ...ev.logs.map((l) => ({ at: l.at, text: l.text }))].slice(-400),
        });
      }
      return;
    }
    if (ev.finished) {
      const text = ev.canceled ? '已取消压缩' : ev.error || ev.text || '压缩完成';
      patchCompactRun(ev.convId, {
        phase: 'finish',
        text,
        finished: true,
        canceled: !!ev.canceled,
        error: ev.error || '',
        result: text,
        summary: ev.summary || '',
        coveredCount: ev.coveredCount || 0,
        removed: ev.removed || 0,
        durationMs: ev.durationMs || 0,
        ...(ev.logs ? { logs: ev.logs.map((l) => ({ at: l.at, text: l.text })) } : {}),
        ...(ev.startedAt ? { startedAt: ev.startedAt } : {}),
      });
      return;
    }
    patchCompactRun(ev.convId, {
      source: 'manual',
      phase: ev.phase || 'prepare',
      text: ev.text || '',
      done: ev.done || 0,
      total: ev.total || 0,
      ...(ev.startedAt ? { startedAt: ev.startedAt } : {}),
      ...(ev.logs ? { logs: ev.logs.map((l) => ({ at: l.at, text: l.text })) } : {}),
      finished: false,
      canceled: false,
      error: '',
      result: '',
    });
  });
  /* 工具中文名与附图上限的唯一来源在后端:启动时拉一次,覆盖前端兜底表 */
  go?.main?.App?.ToolLabelSets?.()
    ?.then((sets) => applyToolLabelSets(sets))
    .catch(() => undefined);
  go?.main?.App?.AttachImageLimit?.()
    ?.then((n: number) => setAttachLimit(n))
    .catch(() => undefined);
  /* 启动提示(当前:旧格式提示词文件被停用并备份);后端只探测一次,这里取一次即可 */
  go?.main?.App?.ConsumeStartupNotice?.()
    ?.then((msg: string) => {
      if (msg) toastMsg(msg);
    })
    .catch(() => undefined);
  /* 临时工作区根目录:历史栏分组模式据此区分「临时对话」与「已打开的项目」 */
  go?.main?.App?.WorkspaceRootDir?.()
    ?.then((p: string) => (workspaceRoot.value = p || ''))
    .catch(() => undefined);
  if (go?.main?.App?.GetConfig) {
    go.main.App.GetConfig()
      .then((cfg: Partial<Settings>) => {
        const normalized = normalizeSettings(cfg);
        settings.value = normalized;
        /* 与 persistSettings 保持一致:同步主题镜像,供下次启动防闪烁 */
        writeThemeMirror(normalized.theme);
      })
      .catch(() => undefined)
      .finally(() => {
        settingsLoaded.value = true;
      });
  } else {
    settingsLoaded.value = true;
  }
});

/* 启动时修复上次异常退出(应用被关闭/崩溃)留下的「没跑完的气泡」:
 * 流没有收尾事件,落盘的气泡可能停在
 *   ① 工具段 status=running(永远转圈)
 *   ② think/text 段 open 且 streaming=true(停在半截,连提示都没有)
 * ③ 气泡刚创建、streaming=true 但还没有任何段
 * 三种都闭合段 + 在气泡下方补一条中断提示(与流式收尾同一套展示,带「继续」),
 * 否则用户只看到回复静默停住。需等 useChatStore 恢复(chatRestored)后再执行,
 * 否则恢复的数据会覆盖清理结果。 */
watch(chatRestored, (restored) => {
  if (!restored) return;
  setChat((s) => {
    let dirty = false;
    const conversations = s.conversations.map((c) => {
      const messages = c.messages.map((m) => {
        const segs = m.segments || [];
        const runningTool = segs.some((st) => st.type === 'tool' && st.status === 'running');
        /* 只认「气泡仍在流式中」或「工具段卡在 running」这两种铁证;
         * 不用「段 open」单独判定,避免正常收尾后的历史气泡被误标中断 */
        if (!m.streaming && !runningTool) return m;
        dirty = true;
        return {
          ...m,
          streaming: false,
          playFast: false,
          /* 耗时定格:已落盘的累计 + 关窗前的运行时间(已在 pagehide 里定格过则直接用);
           * 老数据没有 elapsedMs 时按 startedAt 估算,总比没有强 */
          elapsedMs: replyElapsedMs(m),
          startedAt: undefined,
          segments: segs.map((st) => {
            if (st.type === 'tool' && st.status === 'running')
              return { ...st, status: 'interrupted' as const, error: '应用在上次执行中被关闭,工具已中断' };
            if ((st.type === 'think' || st.type === 'text') && st.open) return { ...st, open: false };
            return st;
          }),
          ...(m.interrupt
            ? {}
            : {
                interrupt: {
                  kind: 'error' as const,
                  message: '应用在上次执行中被关闭,本轮回复已中断',
                  detail:
                    '应用在上次执行中被关闭(或崩溃),这一轮回复没有收到完成/失败事件,已生成的内容保留。\n' +
                    '点「继续」会重发被中断的那次请求:此前已完成的工具步骤原样保留,不新增对话消息。',
                  at: Date.now(),
                },
              }),
        };
      });
      return { ...c, messages };
    });
    return dirty ? { ...s, conversations } : s;
  });
});

/* 应用主题 / 字号 / 字体(CSS 变量):--font-size 作用于界面, --bubble-font-size 仅作用于气泡与历史列表 */
watch(
  () => [
    settings.value.theme,
    settings.value.uiFontSize,
    settings.value.bubbleFontSize,
    settings.value.fontFamily,
  ],
  () => {
    document.documentElement.setAttribute('data-theme', settings.value.theme);
    document.documentElement.style.setProperty('--font-size', `${settings.value.uiFontSize}px`);
    document.documentElement.style.setProperty('--bubble-font-size', `${settings.value.bubbleFontSize}px`);
    document.documentElement.style.setProperty('--font-family', fontCss(settings.value.fontFamily));
  },
  { immediate: true }
);

/* 模型不再需要「回退到默认模型」的写回逻辑:model 是计算属性,
 * 对话自己指定的模型不在设置列表里时自动回退到默认模型(见上方 model 计算属性),
 * 不会把回退结果写进任何对话,设置里补回该模型后原对话又自动恢复用它。 */

/* 启动模式:new → 忽略上次对话,保持首帧的新会话(activeId=null,零闪烁);
 * last → 恢复上次关闭时的会话。恢复决策提前到 settings 加载完成
 * (不再等 chatRestored),且只在索引中的会话仍存在时恢复。 */
watch(
  [settingsLoaded, () => settings.value.startMode, lastActiveId, () => chat.value.activeId, conversations],
  () => {
    if (!settingsLoaded.value) return;
    if (
      settings.value.startMode === 'last' &&
      lastActiveId.value &&
      !chat.value.activeId &&
      conversations.value.some((c) => c.id === lastActiveId.value)
    ) {
      setChat((s) => ({ ...s, activeId: lastActiveId.value }));
    }
  }
);

/* 历史保留:超限自动清理最旧会话(新的在前,裁掉尾部;被裁的是当前激活会话则回退到第一条)。
 * 被裁的对话立即通知宿主回收它的进程资源(协同 agent、后台任务):不通知的话,
 * 它们的进程还在跑,但对话已从界面消失 → 后台任务面板看不到、关不掉,关闭应用时
 * 还被关闭保护数进去。不删磁盘数据(与显式删除不同)。 */
watch([() => settings.value.historyLimit, () => conversations.value.length], () => {
  const limit = settings.value.historyLimit;
  if (!limit || limit <= 0) return;
  const dropped: string[] = [];
  setChat((s) => {
    if (s.conversations.length <= limit) return s;
    const keep = s.conversations.slice(0, limit);
    const nextActive = keep.some((c) => c.id === s.activeId) ? s.activeId : keep.length ? keep[0].id : null;
    for (const c of s.conversations.slice(limit)) dropped.push(c.id);
    return { conversations: keep, activeId: nextActive };
  });
  for (const id of dropped) {
    void window.go?.main?.App?.ForgetConvRuntime?.(id)?.catch(() => undefined);
  }
});

/* ---------- 气泡路径点击打开 ----------
 * 按路径类型分流:目录→资源管理器;exe→二次确认;文本→自带预览层;其他→默认程序。 */
const openPath = async (path: string, external = false) => {
  const go = window.go;
  if (!go?.main?.App?.InspectPath) {
    toastMsg('浏览器预览模式不支持打开本地文件');
    return;
  }
  const info: PathInspect = await go.main.App.InspectPath(path);
  if (info.error) {
    toastMsg(`${path} — ${info.error}`);
    return;
  }
  if (info.isDir) {
    void go.main.App.OpenDirInExplorer(path);
    return;
  }
  if (info.isExecutable) {
    askExeConfirm(path);
    return;
  }
  if (info.isText && !external) {
    const res: TextPreview = await go.main.App.ReadTextPreview(path);
    if (res.error) {
      toastMsg(res.error);
      return;
    }
    showTextPreview(baseNameOf(path), res.content, res.truncated);
    return;
  }
  const err = await go.main.App.OpenExternal(path);
  if (err) toastMsg(err);
};

/** 确认后执行 exe */
const confirmRunExe = async () => {
  if (!exeConfirmPath.value) return;
  const go = window.go;
  if (go?.main?.App?.OpenExternal) {
    const err = await go.main.App.OpenExternal(exeConfirmPath.value);
    if (err) toastMsg(err);
  }
  exeConfirmPath.value = null;
};



/** 消息列表实例(经 ChatPane 暴露):搜索命中跳转、新建对话后聚焦输入框 */
const chatPaneRef = ref<{ jumpToMsg?: (id: string) => void; focusComposer?: () => void } | null>(null);

/** 新建对话后把焦点交给输入框(等输入区渲染完成,直接可打字) */
const focusComposerAfterNew = () => nextTick(() => chatPaneRef.value?.focusComposer?.());

/* ---------- 会话增删改与消息补丁(逻辑见 composables/useConversations) ---------- */
const {
  selectConv,
  ensureConvWorkspace,
  makeConv,
  newConv,
  newConvInWorkspace,
  pendingDelete,
  deleteConv,
  doDeleteConv,
  confirmDeleteConv,
  patchConv,
  renameConv,
  togglePinConv,
  openFolder,
  withMessagesChanged,
  patchMsg,
  accumulateUsage,
  toWailsMsg,
  toHistory,
  resumeHistory,
} = useConversations({
  chat,
  setChat,
  onNotify: (msg) => toastMsg(msg),
  onAfterNew: () => focusComposerAfterNew(),
  onBeforeDelete: (convId) => {
    /* 并发支持:删除正在流式的对话前先停掉其请求,避免后台继续执行 + 句柄泄漏;
     * 该对话的排队消息一并丢弃(对话都没了,没有可发的去处) */
    stopConvStream(convId);
    clearQueue(convId);
    /* 该对话派出去的协同 agent 也要停:它们与主对话共享工作区,不停就会在
     * 「对话已被删除」之后继续在后台跑、继续改用户的文件(后端也会兜一层) */
    window.go?.main?.App?.CollabStopAll?.(convId, '对话已删除')?.catch(() => undefined);
    /* 该对话的输入区附件草稿一并丢弃(对话都没了,没有可恢复的去处) */
    dropAttachDraft(convId);
  },
  /* 「自动批准模式」开启时,新建对话默认勾选输入区的「自动批准」 */
  autoApproveByDefault: () => settings.value.autoApproveDefault === true,
});

/** 停止指定对话的进行中流式(仅该对话;doStop 内部会从 streamStops 移除并收尾)。
 * 并发支持的关键:跨对话的流式不受影响。 */
const stopConvStream = (convId: string) => {
  streamStops.get(convId)?.();
};

/** 更新「正在接收流式」的对话集合(响应式替换,保证 computed 触发) */
const markConvStreaming = (convId: string, on: boolean) => {
  const next = new Set(streamingConvIds.value);
  if (on) next.add(convId);
  else next.delete(convId);
  streamingConvIds.value = next;
};

/** 按 callId 移除某对话的待确认工具调用(用户已确认/拒绝) */
const removeToolAskByCallId = (callId: string) => {
  for (const [cid, ask] of Object.entries(toolAsks.value)) {
    if (ask.callId === callId) {
      const next = { ...toolAsks.value };
      delete next[cid];
      toolAsks.value = next;
      return;
    }
  }
};

/** 按 callId 移除某对话的待确认表单(已提交/取消) */
const removeFormAskByCallId = (callId: string) => {
  stopFormAutoSkip(callId);
  for (const [cid, ask] of Object.entries(formAsks.value)) {
    if (ask.callId === callId) {
      const next = { ...formAsks.value };
      delete next[cid];
      formAsks.value = next;
      return;
    }
  }
};

/** 清除指定对话的待确认工具调用与表单(流式停止/异常结束时调用) */
const clearConvAsks = (convId: string) => {
  const pendingForm = formAsks.value[convId];
  if (!toolAsks.value[convId] && !pendingForm) return;
  if (pendingForm) stopFormAutoSkip(pendingForm.callId);
  const t = { ...toolAsks.value };
  delete t[convId];
  toolAsks.value = t;
  const f = { ...formAsks.value };
  delete f[convId];
  formAsks.value = f;
};


/* ---------- 自动批准:AI 提问倒计时自动跳过(逻辑见 composables/useFormAutoSkip) ---------- */
const { formCountdowns, stopFormAutoSkip, stopAllFormAutoSkips, startFormAutoSkip } = useFormAutoSkip({
  formAsks,
  /* 到期:提示后自动提交空答案,模型按「未获得回答」继续 */
  onTimeout: (callId) => {
    toastMsg('自动批准:AI 提问超时,已自动跳过');
    answerForm(callId, '');
  },
});

/* 用户在表单里开始操作(点击选项/输入文字/按键)→ 停止该表单的自动跳过计时:
 * 已在填写就不该再被倒计时跳过,避免填到一半被打断(未在计时则不提示) */
const onFormInteract = (callId: string) => {
  if (stopFormAutoSkip(callId)) toastMsg('已开始填写,自动跳过已取消');
};


/* ---------- 搜索(悬浮层,逻辑见 composables/useSearch) ---------- */
const { searchOpen, searchQuery, searchScope, searchHits, jumpToSearchHit } = useSearch({
  conversations: () => conversations.value,
  active: () => active.value,
  activeId: () => activeId.value,
  onSelectConv: (id) => selectConv(id),
  onJumpToMsg: (msgId) => chatPaneRef.value?.jumpToMsg?.(msgId),
});


/* ---------- 中断提示(异常中断 / 用户主动停止) ---------- */

/** 提示条标题行:错误原文的第一句,过长截断(详情里保留全文) */
const interruptHeadline = (err?: string): string => {
  const line =
    (err || '').split('\n').map((s) => s.trim()).find(Boolean) || '模型调用失败';
  return short(line, 160);
};

/** 提示条详情:错误原文 + 请求上下文(模型 / 请求 id / 时间),「查看详情」展开时显示 */
const interruptDetail = (err: string | undefined, modelName: string, requestId: string): string =>
  [
    err || '未知错误',
    '',
    `模型:${modelName}`,
    `请求 id:${requestId}`,
    `时间:${new Date().toLocaleString()}`,
  ].join('\n');

/* ---------- 流式请求核心:向指定会话发起一次回复(可省略追加用户消息) ---------- */
const sendPrompt = (
  convId: string,
  prompt: string,
  opts: {
    appendUser: boolean;
    history: WailsChatMessage[];
    isFirst: boolean;
    /** 早期对话已压缩为摘要(A1):Go 端直接复用,避免重复压缩 */
    compacted?: { summary: string; count: number };
    /** 随本次请求一起发送的图片(排队发送时来自入队时的快照) */
    images?: PickedImage[];
    /** 随本次请求一起发送的文件与文件夹(同上) */
    files?: PickedFile[];
    /** 续写已有气泡(「继续」):复用这条被中断的回复,已完成的段原样保留,
     *  新内容追加在其后,不新建气泡 */
    resumeMsgId?: string;
    loopOriginal?: string;
  }
) => {
  const { appendUser, history, isFirst, compacted, images, files, resumeMsgId } = opts;
  /* 归因打点:一轮回复从这里起步,卡顿发生时能对上「是发送导致的」 */
  perfMark('send');
  /* A1 摘要覆盖条数的累计值:一轮请求可能触发多次压缩(每轮工具循环前检查),事件回写必须基于累计值 */
  let compactedCount = compacted?.count || 0;
  /* 读当前气泡:中断定格耗时要用它最近一次写回的累计值 */
  const msgOf = (id: string): ChatMessage | undefined =>
    conversations.value.find((c) => c.id === convId)?.messages.find((m) => m.id === id);

  const go = window.go;
  if (!go?.main?.App?.StartStream) {
    toastMsg('当前为浏览器预览模式,请运行 wails dev 使用真实模型');
    return;
  }
  /* 最后活动时刻(历史栏分组按它倒序):发一轮消息就刷新,不必等 done */
  patchConv(convId, { updatedAt: Date.now() });
  /* 当前对话的思考强度:对话未手动设置过时跟随「新对话默认思考强度」 */
  const convTh = normalizeThinking(conversations.value.find((c) => c.id === convId)?.thinking);
  const thinking = convTh ?? settings.value.defaultThinking;

  if (appendUser) {
    /* 附件只留路径与文件名(缩略图渲染时再按 path 取),构造见 utils/streamPayload */
    const userMsg = buildUserMessage({ id: uid(), time: nowTime(), prompt, images, files });
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? {
              ...c,
              messages: [...c.messages, userMsg],
              /* 只有首条消息才写「文本截断」占位标题/摘要:
               * 后续消息若继续写,会把标题模型生成的标题覆盖回该条消息的截断文本
               * (表现为「标题模型调用了,标题却总是截断」)。
               * 用户手动重命名过 → 标题保持用户的名字。 */
              ...(isFirst && !c.titleEdited ? { title: short(prompt, 16) } : {}),
              ...(isFirst ? { summary: short(prompt, 18) } : {}),
            }
          : c
      ),
    }));
  }

  /* 占位 AI 消息(流式回填);「继续」时复用被中断的那条气泡,不新建 */
  const resumeMsg = resumeMsgId
    ? conversations.value.find((c) => c.id === convId)?.messages.find((m) => m.id === resumeMsgId)
    : undefined;
  const aiMsgId = resumeMsgId || uid();
  if (resumeMsgId && resumeMsg) {
    /* 续写:已完成的段原样保留,只清掉中断提示与上一轮的收尾标志;
     * elapsedMs(之前几段已定格的累计耗时)保持不动,只把 startedAt 重置为本次请求的开始,
     * 气泡右下角的耗时便在原来的基础上继续累加 */
    patchMsg(convId, resumeMsgId, {
      interrupt: undefined,
      streaming: true,
      playFast: false,
      thinkDone: false,
      startedAt: Date.now(),
      view: undefined,
    });
  } else {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? {
              ...c,
              messages: [
                ...c.messages,
                buildAiPlaceholder(aiMsgId, nowTime(), Date.now()),
              ],
            }
          : c
      ),
    }));
  }

  /* 显式告知消息列表:把这条 AI 气泡对齐到视口顶部(回复自上而下生长) */
  requestAlign(aiMsgId);
  if (conversations.value.find(c => c.id === convId)?.loopMode) void flushNow({ force: true });

  const requestId = uid();
  /* 本次请求使用的模型 = **目标对话自己的**模型,不是 model(那是当前激活对话的):
   * 排队消息出队、后台对话的「继续/重新生成」都会在另一个对话正被看着时走到这里,
   * 用 model.value 会把激活对话的模型发给目标对话(模型串线)。
   * 顺带记一份:播放期间(可能跨几十秒)切换模型时,速度样本仍记到发起请求的模型上。 */
  const reqModel = modelForConv(convId) || model.value;
  /* 渲染播放速率:初始取该模型最近 3 条回复的平均输出速度(字符/秒),仅作
   * 首个实时样本到达前的兜底;流开始后由 liveRate 实时测量接管。 */
  const playRate = avgSpeed(reqModel);
  streamRate.value = playRate;

  /* 渲染播放器:数据层(段模型)与播放层(分批揭示)都在 composables/useStreamPlayer 内,
   * 这里只负责发起请求、分派事件与收尾回调 */
  const player = createStreamPlayer({
    msgId: aiMsgId,
    model: reqModel,
    initialRate: playRate,
    /* 平滑流式输出(设置里可关):关掉回到按批揭示的旧节奏 */
    smooth: settings.value.smoothStream !== false,
    tokRate: rateRefFor(tokRates, convId),
    liveTokRate: rateRefFor(liveTokRates, convId),
    patch: (p: Partial<ChatMessage>) => patchMsg(convId, aiMsgId, p),
    onFinished: (s) => finishDone(s),
    onIdle: () => flushQueue(convId),
    clearStopHandle: () => streamStops.delete(convId),
    /* 续写已有气泡:保留旧段,新事件的轮次整体后移(不得与旧段混进同一渲染块);
     * 旧正文段的播放游标在播放器内预置为全文长度,不会重播。 */
    initialSegments: resumeMsg?.segments,
    roundOffset: resumeMsg?.segments?.length
      ? resumeMsg.segments.reduce((mx, s) => Math.max(mx, s.round ?? 0), 0) + 1
      : 0,
  });

  /* 首条消息 → 用标题模型生成标题与摘要(覆盖发送时的文本截断)。
   * 在 done 事件里立即发起,不依赖气泡播放完成:窗口最小化/切后台时
   * requestAnimationFrame 会被暂停,播放回调迟迟不触发,标题就会一直停在截断。 */
  const generateMeta = () => {
    if (!isFirst) return;
    if (!settings.value.titleModel) {
      console.warn('[meta] 未配置标题生成模型,标题保持文本截断');
      return;
    }
    go.main.App.GenerateMeta(prompt)
      .then((res) => {
        if (res.error) {
          console.warn('[meta] 标题生成失败:', res.error);
          toastMsg(`标题生成失败:${res.error}`);
          return;
        }
        if (res.title || res.summary) {
          /* 用户已手动重命名过 → 标题保持用户的名字,只回填摘要 */
          const convNow = chat.value.conversations.find((c) => c.id === convId);
          patchConv(convId, {
            ...(res.title && !convNow?.titleEdited ? { title: res.title } : {}),
            ...(res.summary ? { summary: res.summary } : {}),
          });
        }
      })
      .catch((e) => {
        console.warn('[meta] 标题生成异常:', e);
        toastMsg('标题生成失败:调用出错');
      });
  };

  /* 已提示过「关闭自动版本快照」的对话(见 git_scale.go 的规模熔断):只提示一次 */
  const scaleWarned = new Set<string>();

  /* 流式结束收尾:耗时落定 + 自动 git 提交(对话快照 + 工作区改动) */
  const finishDone = (reqStats?: ReplyStats) => {
    /* 用量已在每轮 usage 事件实时累加,此处不再累加(done 的 usage 为全部轮次
     * 累计,重复累加会 double-count);仅把 stats 附到消息上。 */
    /* 耗时落定:本气泡累计(此前被中断的几段 + 本次请求时长),并清掉 startedAt。
     * 中断过又「继续」的气泡,右下角显示的是各段之和,而不是只算最后一次请求。 */
    patchMsg(convId, aiMsgId, {
      elapsedMs: (msgOf(aiMsgId)?.elapsedMs ?? 0) + (reqStats?.totalMs ?? 0),
      startedAt: undefined,
    });

    /* 对话完成 → 自动 git 提交(对话快照 + 工作区文件改动)。
     * 延后一拍读取最新 conversations(含刚回填的回复)。 */
    if (go.main.App.CommitWorkspace) {
      window.setTimeout(() => {
        const convNow = chat.value.conversations.find((c) => c.id === convId);
        if (!convNow) return;
        /* 版本快照也是落盘:同样剥掉播放视图 view(与 SaveConversation 共用 useChatStore 的同一口径),
         * 否则流式期间收尾提交会把截断副本写进 git 快照 */
        go.main.App.CommitWorkspace(convId, convNow.title, convNow.summary, messagesForDisk(convNow.messages))
          .then((res) => {
            /* 把本次提交(无改动时是当前 HEAD)记到这条回复上:
             * 气泡「回退到此回复」据此把工作区代码回到这条回复产生时的状态 */
            if (res.hash) patchMsg(convId, aiMsgId, { headCommit: res.hash });
            if (res.committed) toastMsg(`已提交版本 ${res.hash.slice(0, 7)}`);
            /* 工作区规模超出内置版本管理上限时后端会整体熔断该对话的自动快照,
             * 这里只提示一次,不打扰后续每一轮 */
            if (res.message && res.message.includes('自动版本快照') && !scaleWarned.has(convId)) {
              scaleWarned.add(convId);
              toastMsg(res.message);
            }
          })
          .catch(() => undefined);
      }, 120);
    }
  };

  /* 把「本轮收尾时还没被消费」的引导退回排队:撤掉气泡上的引导标记,再按原始
   * 附件重新排队(本轮收尾时作为普通用户消息发出)。
   * 三个入口共用:guidance_lost(旧路径兜底)、done/error 事件自带的 lostGuidance、
   * 用户主动停止(那时订阅已断,后端再也发不出事件,只能由前端自己退)。 */
  const recoverLostGuidance = (gConv: string, injectedList: string[]) => {
    /* 同一终态可能通过旧 guidance_lost 兜底路径和 lostGuidance 字段各到一次。
     * 只有仍持有本地备份的引导才允许恢复;备份已取走/已消费的事件必须幂等忽略,
     * 否则同一条引导会被再次当作普通消息发出去。 */
    const recovered: Array<{ injected: string; backed: NonNullable<ReturnType<typeof takeGuided>> }> = [];
    for (const injected of injectedList.filter(Boolean)) {
      const backed = takeGuided(gConv, injected) ?? takePendingGuided(gConv, injected);
      if (backed) recovered.push({ injected, backed });
    }
    if (!recovered.length) return;
    const keys = new Set(recovered.map((x) => x.injected));
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) => {
        if (c.id !== gConv) return c;
        const msgs = c.messages.map((m) => {
          if (!m.guides || !m.guides.length) return m;
          /* note.key 是实际注入给模型的完整文本(含附件清单),用它对照事件内容;
           * 旧数据没有 key,回退比对正文 */
          const kept = m.guides.filter((g) => !keys.has(g.key || g.text));
          return kept.length === m.guides.length ? m : { ...m, guides: kept };
        });
        return { ...c, messages: msgs };
      }),
    }));
    for (const { backed } of recovered) {
      /* 退回排队的必须是「正文 + 原附件」,而不是拼了路径清单的注入文本
       * (否则重新发送会重复一份清单) */
      enqueueSend(gConv, backed.text, backed.images, backed.files || []);
    }
    toastMsg('引导没能进入本轮回复,已改为排队发送');
  };

  const unsub = window.runtime?.EventsOn('chat:stream', (ev: WailsStreamEvent) => {
    if (player.isFinished() || ev.requestId !== requestId) return;
    /* 实时速率采样:增量按实际到达统计(不放在 feed 内,
     * 避免乱序重放时对同一 delta 重复计数);播放节奏只跟正文增量走 */
    if ((ev.kind === 'think_delta' || ev.kind === 'text_delta') && ev.delta) {
      player.sampleRate(ev.delta, ev.kind === 'text_delta');
    }
    if (ev.kind === 'arg_delta' && ev.chars) player.sampleArgDelta(ev.chars);
    switch (ev.kind) {
      /* 压缩上下文的过程卡片(虚拟工具,不是模型发起的调用):同一份状态喂给
       * 状态栏与面板(compactRuns),同时照常进段模型在气泡里渲染成一张卡片。
       * 关掉面板/切走对话都不影响它 —— 这正是之前「压缩黑箱」的根因。 */
      case 'tool_begin':
        if (ev.tool === COMPACT_TOOL) {
          patchCompactRun(convId, {
            source: 'auto',
            phase: 'prepare',
            text: '正在准备压缩…',
            done: 0,
            total: 0,
            startedAt: Date.now(),
            finished: false,
            canceled: false,
            error: '',
            result: '',
            logs: [],
          });
        }
        player.feed(ev);
        break;
      case 'tool_progress':
        if (ev.tool === COMPACT_TOOL) {
          const prev = compactRuns.value[convId];
          /* 自动压缩没有独立 topic:它的过程日志也走这条事件(compactLog=true),
           * 追加进同一份 logs —— 面板里两种压缩看到的是同一种「过程列表」 */
          patchCompactRun(convId, {
            phase: ev.compactPhase || prev?.phase || '',
            text: ev.compactLog ? prev?.text || '' : ev.result || prev?.text || '',
            done: ev.compactDone ?? prev?.done ?? 0,
            total: ev.compactTotal || prev?.total || 0,
            ...(ev.compactLog && ev.result
              ? { logs: [...(prev?.logs || []), { at: Date.now(), text: ev.result }].slice(-400) }
              : {}),
          });
        }
        player.feed(ev);
        break;
      case 'tool_result':
        if (ev.tool === COMPACT_TOOL) {
          const prev = compactRuns.value[convId];
          const startedAt = prev?.startedAt ?? Date.now();
          patchCompactRun(convId, {
            phase: 'finish',
            text: ev.result || prev?.text || '',
            finished: true,
            canceled: (ev.error || '').includes('取消'),
            error: ev.error || '',
            result: ev.error || ev.result || '',
            durationMs: Math.max(0, Date.now() - startedAt),
          });
        }
        if (ev.callId) removeFormAskByCallId(ev.callId);
        player.feed(ev);
        break;
      case 'think_begin':
      case 'think_delta':
      case 'think_end':
      case 'text_begin':
      case 'text_delta':
      case 'text_end':
        /* ask_user 的结果已回传(提交 / 取消 / 后端超时跳过)→ 立刻撤掉表单面板:
         * Go 端已经不再等待这个 callId,面板留着就是点不动的僵尸表单(点了提交也没人接)。
         * 其余工具没有待填表单,removeFormAskByCallId 是空操作。 */
        if (ev.callId) removeFormAskByCallId(ev.callId);
        player.feed(ev);
        break;
      case 'usage':
        if (ev.tool === 'loop_verify') {
          if (ev.usage) accumulateUsage(convId, ev.usage, true);
          break;
        }
        /* 每轮工具调用结束,模型返回具体用量 → 实时累加会话统计。
         * 状态栏的上下文占用(lastInputTokens)与总 token 数随之即时刷新,
         * 不必等整个 agent 循环结束。
         * 同时把「本次请求速度」定稿冻结:这一轮请求结束了,气泡右下角继续显示这一轮的
         * 读数(用户要求不退回占位「~」),下一轮请求(工具执行完再发起)从自己的首字重新计时。
         * 定稿用本轮真实 completionTokens 当分子(比估算准),分母是前端测的「首字到现在」。 */
        if (ev.usage) accumulateUsage(convId, ev.usage);
        player.endRequest(ev.usage?.completionTokens);
        break;
      case 'done': {
        /* 收尾时仍未消费的引导:后端把它们搭在这个事件上交回来。
         * 再晚一步这里就 unsub 了,单独的 guidance_lost 事件根本收不到
         * (那段「撤气泡 + 退回排队」的恢复逻辑曾经是结构性死代码)。 */
        if (ev.lostGuidance?.length) recoverLostGuidance(ev.convId || convId, ev.lostGuidance);
        unsub?.();
        /* 停止句柄保留到播放结束(fastFinish 才移除):
         * done 后气泡还在逐批播放,此时用户「立即发送」排队消息或点停止,
         * 仍需能把这条消息瞬间收尾,否则它会永远停在 streaming 态。 */
        markConvStreaming(convId, false);
        /* 任务正常结束 → 历史栏标记「任务已完成」(切到该对话即清除) */
        markConvDone(convId);
        /* 侧栏时间从「首次创建时刻」改为「本轮完成时刻」:done 即 agent 正常收尾,
         * 把当前 HH:MM 写回对话,随 UI 状态索引持久化。用户主动停止 / 异常中断
         * 不走这条分支(它们不写 time),因此那两种结束不会冒充「完成」。 */
        patchConv(convId, { time: nowTime(), updatedAt: Date.now() });
        /* done 事件闭合所有打开的段;数据已全,剩余内容由播放器播完
         * (严格段序不跳过),播放完成回调 player 内部统一收尾。
         * 注意:不能走 feed(它会 patch streaming:false 造成一帧全显闪烁)。 */
        player.markDone(ev);
        /* 首条消息 → 标题/摘要生成(用标题模型,不等播放动画结束) */
        generateMeta();
        /* 任务完成提示音(开关开启时) */
        if (settings.value.notifySound) playDoneSound(settings.value.notifySoundStyle, settings.value.notifyVolume);
        break;
      }
      case 'error': {
        /* 异常收尾同样带未消费的引导(输出预算耗尽 / 模型连续失败 / 循环检测):
         * 引导已入账却永远不会被消费,不退回来就是「引导气泡悬空 + 错误气泡」 */
        if (ev.lostGuidance?.length) recoverLostGuidance(ev.convId || convId, ev.lostGuidance);
        unsub?.();
        streamStops.delete(convId);
        markConvStreaming(convId, false);
        clearConvAsks(convId);
        /* 异常结束不算任务完成,清掉可能残留的完成标识 */
        clearConvDone(convId);
        /* 异常中断:先把已执行的耗时定格(abort 会把 streaming 置 false,
         * 之后再算就拿不到本次请求的运行时间了) */
        const errElapsed = replyElapsedMs(msgOf(aiMsgId) ?? {});
        /* error 事件入模型(done:true),再把 running 工具段标记为中断;
         * 异常结束 → 已生成内容瞬间全显,不再逐批播放。 */
        player.abort(ev);
        /* 气泡下方留一条中断提示(可展开详情、可继续):toast 会一闪而过,
         * 异常中断在对话里必须留下常驻痕迹,否则用户只看到回复突然停住。 */
        patchMsg(convId, aiMsgId, {
          elapsedMs: errElapsed,
          startedAt: undefined,
          interrupt: {
            kind: 'error',
            message: interruptHeadline(ev.error),
            detail: interruptDetail(ev.error, reqModel, requestId),
            at: Date.now(),
          },
        });
        /* 中断状态立刻落盘:用户看到报错后很可能马上关窗,不能等 400ms debounce */
        flushNow();
        /* toast 只显示首句结论:错误详情可能是多行诊断(如「输出预算耗尽」
         * 会带上用量与操作指引),整段塞进这条无宽度限制的提示条会铺满屏幕;
         * 全文仍留在气泡下方的中断提示条里(可展开) */
        toastMsg(interruptHeadline(ev.error));
        /* 异常也算本轮结束:排队消息继续发(避免用户排队的消息永远卡住) */
        flushQueue(convId);
        break;
      }
      case 'tool_ask':
        /* agent:写操作需要用户确认(Go 端阻塞等待 AnswerToolAsk)。按对话隔离存储。
         * 该对话开启「自动批准」时不弹确认条,直接回「允许一次」。 */
        if (ev.tool !== 'loop_delivery' && convAutoApprove(ev.convId || convId)) {
          window.go?.main?.App?.AnswerToolAsk(ev.callId || '', true).catch(() => undefined);
          toastMsg(`自动批准:已同意${toolLabel(ev.tool || '')}`);
          break;
        }
        if (ev.convId) {
          toolAsks.value = {
            ...toolAsks.value,
            [ev.convId]: { callId: ev.callId || '', tool: ev.tool || '', args: ev.args || '' },
          };
        }
        /* 授权请求提示音(开关开启时) */
        if (settings.value.notifySound) playAuthSound(settings.value.notifySoundStyle, settings.value.notifyVolume);
        break;
      case 'tool_form':
        /* agent:ask_user 表单提问(Go 端阻塞等待 AnswerForm) */
        {
          let parsed: { title?: string; questions?: FormAsk['questions'] } = {};
          try {
            parsed = JSON.parse(ev.args || '{}');
          } catch {
            /* 参数非法:直接回空,避免卡死 */
            window.go?.main?.App?.AnswerForm(ev.callId || '', '').catch(() => undefined);
            break;
          }
          if (ev.convId) {
            formAsks.value = {
              ...formAsks.value,
              [ev.convId]: {
                callId: ev.callId || '',
                title: parsed.title,
                questions: parsed.questions || [],
              },
            };
          }
          /* 问卷提问提示音(开关开启时) */
          if (settings.value.notifySound) playFormSound(settings.value.notifySoundStyle, settings.value.notifyVolume);
          /* 该对话开启「自动批准」→ 启动 5 分钟倒计时,到期自动跳过 */
          if (ev.convId && convAutoApprove(ev.convId)) startFormAutoSkip(ev.callId || '');
        }
        break;
      case 'loop_detected':
        /* 工具调用疑似陷入循环:弹窗让用户决定继续或结束(Go 端阻塞等待 AnswerLoop)。
         * 该对话开启「自动批准」时自动选择「继续」。 */
        if (convAutoApprove(ev.convId || convId)) {
          window.go?.main?.App?.AnswerLoop(ev.requestId, true);
          toastMsg('自动批准:循环检测确认已自动继续');
          break;
        }
        {
          const cont = window.confirm(
            '检测到工具调用可能陷入循环(相同的工具反复调用)。\n\n确定(继续) — 继续执行\n取消(结束) — 结束本次对话'
          );
          go.main.App.AnswerLoop(ev.requestId, cont);
        }
        break;
      case 'guidance':
        /* agent:引导已被模型下一次请求消费(投递时已给过提示,这里不再打扰);
         * 顺手丢掉它的附件备份,免得备份表只增不减 */
        dropGuided(ev.convId || convId, ev.content || '');
        break;
      case 'guidance_lost': {
        /* agent:引导投递后本轮恰好结束,没能进入模型上下文 → 撤掉刚插的气泡,
         * 退回排队(它会在本轮收尾时正常发出,那时再作为普通用户消息出现) */
        recoverLostGuidance(ev.convId || convId, [ev.content || '']);
        break;
      }
      case 'ctx_budget': {
        /* 引擎每轮下发本轮的预算口径(窗口/固定开销/消息预算/触发点) */
        const b = { limit: ev.ctxLimit ?? 0, fixed: ev.ctxFixed ?? 0, budget: ev.ctxBudget ?? 0, trigger: ev.ctxTrigger ?? 0, est: ev.ctxEst ?? 0 };
        /* 按事件所属对话存:并发对话各自下发,只存一个值会互相盖(状态栏读到别人的刻度) */
        if (b.limit > 0) ctxBudgets.value = { ...ctxBudgets.value, [ev.convId || convId]: b };
        break;
      }
      case 'model_retry':
        /* agent:模型调用失败(网络波动等),正在自动重试。失败的这一次尝试作废,
         * 气泡右下角的请求速度跟着收口(读数保持到重试的请求测出新值)。 */
        toastMsg(ev.content || '模型调用失败,正在重试');
        player.endRequest();
        break;
      case 'model_switched':
        /* agent:工具循环进行中切换的模型已在下一次请求生效 */
        toastMsg(ev.content || '已切换模型,下一次请求生效');
        break;
      case 'context_compacted':
        /* 上下文已压缩。silent = 引擎的例行通知(微压缩/媒体降级/压缩结果):
         * 不弹提示条——它们是引擎行为,不是任务内容,每次都弹会盖住气泡正文。
         * 压缩过程本身由 chat:stream 的压缩卡片(tool_begin/progress/result)实时展示,
         * 这里只负责把摘要与覆盖条数回写进对话状态。 */
        if (!ev.silent) toastMsg(ev.content || '上下文已自动压缩');
        /* 只要拿到覆盖条数就回写进度:摘要生成失败时 summary 为空,若不记录,
         * 下轮请求仍从旧锚点开始 → 同样的旧消息被反复压缩、反复丢弃。
         * 摘要为空表示这段历史已无摘要可复用,沿用旧摘要(可能也是空)。 */
        if (typeof ev.coveredCount === 'number' && ev.coveredCount > 0) {
          compactedCount += ev.coveredCount;
          patchConv(convId, {
            compacted: { summary: ev.summary || compacted?.summary || '', count: compactedCount },
          });
        }
        break;
      default:
        break;
    }
  });

  /* 停止生成:取消 Go 请求,保留已输出的内容(段模型即时闭合,不截断)。
   * done 已到达但气泡仍在播放时也允许「停止」——此时不再取消请求,
   * 直接把剩余内容瞬间全显收尾(否则消息会停在 streaming 态)。 */
  const doStop = () => {
    if (player.isCompleted()) return; // 已收尾过,无需重复
    if (!player.isFinished()) {
      player.markFinished();
      unsub?.();
      clearConvAsks(convId);
      go.main.App.StopStream(requestId);
      markConvStreaming(convId, false);
      /* 用户主动停止:订阅已断开,后端再也发不出任何事件 —— 未消费的引导只能由
       * 前端自己退回排队,否则它会留在气泡上,而模型永远看不到它。 */
      recoverLostGuidance(convId, pendingGuided(convId));
      /* 用户主动中断:耗时定格在中断这一刻(点「继续」会在此基础上继续累加) */
      const stopElapsed = replyElapsedMs(msgOf(aiMsgId) ?? {});
      /* 气泡下方同样留一条提示(可继续),与异常中断同构,
       * 让「为什么这条回复停在这里」在对话里可查 */
      patchMsg(convId, aiMsgId, {
        elapsedMs: stopElapsed,
        startedAt: undefined,
        interrupt: {
          kind: 'stopped',
          message: '已停止生成(用户主动中断)',
          detail: interruptDetail('用户主动中断本次回复,未完成的输出已保留', reqModel, requestId),
          at: Date.now(),
        },
      });
      /* 停止后用户常立刻关窗:中断状态立即落盘,否则重启后看不到这条提示 */
      flushNow();
    }
    /* 用户主动停止 → 已生成内容瞬间全显,不再逐批播放 */
    player.fastFinish();
    /* fastFinish 按设计不走 onIdle,而停止前恢复的未消费引导已入队:
     * 这里补一次 flushQueue,否则它们会永远留在队列里(或被下一条消息插队)。 */
    nextTick(() => flushQueue(convId));
  };
  streamStops.set(convId, doStop);
  markConvStreaming(convId, true);
  /* 新一轮开始:清掉上一轮的完成标识 */
  clearConvDone(convId);

  /* 上下文预算:输入窗口按当前模型解析(设置里按模型设置 → 内置表 → 128K 兜底),
   * 输出上限仅在「模型列表 → 输出上限」有值时注入 max_tokens(0 = 不限制) */
  const maxContextTokens = resolveContextLimit(reqModel, settings.value.modelContexts);
  const maxOutputTokens = outputLimitFor(reqModel, settings.value.modelContexts) ?? 0;
  go.main.App.StartStream(
    buildStreamPayload({
      loopTask: aiMsgId,
      loopOriginal: opts.loopOriginal,
      loopGuides: resumeMsg?.guides?.map(g => g.key || g.text),
      loopCheckpoint: resumeMsg?.segments?.reduce<string | undefined>((last, s) =>
        s.type === 'tool' && s.tool === 'loop_verify' && s.loopReport ? s.loopReport : last, undefined),
      loopMode: !!chat.value.conversations.find((c) => c.id === convId)?.loopMode,
      prompt,
      history,
      model: reqModel,
      convId,
      requestId,
      thinking,
      maxContextTokens,
      maxOutputTokens,
      compactedSummary: compacted?.summary || '',
      compactedCount,
      images,
      files,
    })
  );
};

/** 组装「当前实际上下文」载荷:手动压缩与上下文查看共用同一份口径,
 *  两处若各拼一套,面板显示的东西和压缩真正处理的东西就会不一致。
 *  历史里已被压缩掉的部分由 compactedCount 跳过,后端只处理剩下的部分。 */
const contextPayload = (convId: string, conv: { messages: ChatMessage[]; compacted?: { summary: string; count: number } }) => {
  const history = toHistory(conv.messages);
  const prev =
    conv.compacted && conv.compacted.count > 0
      ? { summary: conv.compacted.summary || '', count: Math.min(conv.compacted.count, history.length) }
      : { summary: '', count: 0 };
  /* 按传入的 convId 取模型,不用「当前激活对话」的 model.value:口径统一成按对话取,
   * 将来在别的对话上调用时不会串 */
  const m = modelForConv(convId);
  return {
    convId,
    history,
    compactedSummary: prev.summary,
    compactedCount: prev.count,
    model: m,
    maxContextTokens: resolveContextLimit(m, settings.value.modelContexts),
  };
};

/** 手动压缩当前对话上下文(上下文面板的「上下文」tab)。
 *  成功后把新摘要写回会话,下一次发送即生效。 */
const compressContext = async (quality: 'quality' | 'max') => {
  const convId = activeId.value;
  const conv = conversations.value.find((c) => c.id === convId);
  const api = window.go?.main?.App;
  if (!convId || !conv) throw new Error('当前没有打开的对话,无法压缩上下文');
  if (!api?.CompressContext) throw new Error('桌面端没有压缩接口(前端与 exe 版本不一致)');
  const payload = contextPayload(convId, conv);
  /* 先落一份本地起步状态:后端第一个进度事件到达前,按钮就该禁用、
   * 面板就该切到过程视图(否则用户点了之后还有一瞬间的「没反应」) */
  const startedAt = Date.now();
  patchCompactRun(convId, {
    source: 'manual',
    quality,
    phase: 'prepare',
    text: '正在准备压缩…',
    done: 0,
    total: 0,
    startedAt,
    finished: false,
    canceled: false,
    error: '',
    result: '',
    summary: '',
    coveredCount: 0,
    removed: 0,
    durationMs: 0,
  });
  let res: Awaited<ReturnType<typeof api.CompressContext>>;
  try {
    res = await api.CompressContext({ ...payload, quality });
  } catch (e) {
    /* 连启动都没成(如「该对话已有压缩在进行中」):只收尾自己刚落的起步状态,
     * 不能盲清 —— 那个「已有压缩」可能正跑着,清掉就看不见它了 */
    if (compactRuns.value[convId]?.startedAt === startedAt) {
      patchCompactRun(convId, {
        phase: 'finish',
        text: String((e as Error)?.message || e),
        finished: true,
        error: String((e as Error)?.message || e),
        result: String((e as Error)?.message || e),
        durationMs: Date.now() - startedAt,
      });
    }
    throw e;
  }
  /* 覆盖条数累加:下次发送时后端按这个数字跳过已压段,与自动压缩完全同一口径 */
  patchConv(convId, { compacted: { summary: res.summary, count: payload.compactedCount + res.coveredCount } });
  return res;
};

/** 查看当前上下文:固定开销 + 逐条消息的估算占用(只读,不改动对话) */
const inspectContext = async () => {
  const convId = activeId.value;
  const conv = conversations.value.find((c) => c.id === convId);
  const api = window.go?.main?.App;
  if (!convId || !conv) throw new Error('当前没有打开的对话');
  if (!api?.InspectContext) throw new Error('桌面端没有上下文查看接口(前端与 exe 版本不一致)');
  return api.InspectContext(contextPayload(convId, conv));
};

/** 取上下文清单某一项的全文(面板点开某一行时用):与 InspectContext 同一份载荷,
 *  后端按同样方式重新组装,下标因此严格对齐 */
const inspectContextDetail = async (index: number) => {
  const convId = activeId.value;
  const conv = conversations.value.find((c) => c.id === convId);
  const api = window.go?.main?.App;
  if (!convId || !conv) throw new Error('当前没有打开的对话');
  if (!api?.InspectContextDetail) throw new Error('桌面端没有上下文详情接口(前端与 exe 版本不一致)');
  return api.InspectContextDetail(contextPayload(convId, conv), index);
};

/** 最近的压缩记录(面板「上下文」tab 顶部显示压前→压后、方式、耗时) */
const compactHistory = async () => {
  const convId = activeId.value;
  const api = window.go?.main?.App;
  if (!convId || !api?.CompactHistory) return [];
  return api.CompactHistory(convId);
};

/* ---------- 排队发送(逻辑见 composables/useSendQueue) ----------
 * 对话正忙时再次发送 → 入队,本轮播放结束后自动发出队首。 */
const { queuedFor, convBusy, enqueueSend, removeQueued, updateQueued, flushQueue, guideQueued, takeGuided, takePendingGuided, dropGuided, pendingGuided, clearQueue } = useSendQueue({
  streamingConvIds,
  conversations: () => conversations.value,
  onNotify: (msg) => toastMsg(msg),
  /* 用箭头延迟求值:dispatchSend / stopConvStream / setChat 都在下方定义 */
  onDispatch: (convId, text, images, files) => dispatchSend(convId, text, images, files),
  onStop: (convId) => stopConvStream(convId),
  /* 引导:交给 Go 端注入到该对话正在运行的请求(模型下一次请求前作为 user 消息追加)。
   * 这里只做 IPC 投递;拿到实际文本后要先调用 commit,由队列先登记可恢复备份,
   * 再更新 UI。不能把 setChat 放在 onGuide 返回前:终态事件可能在 Promise 返回后
   * 立刻到达,旧顺序会先把引导重发成普通消息,随后又补上一条引导行。 */
  onGuide: async (convId, text, images, files, commit) => {
    const goApi = window.go?.main?.App;
    if (!goApi?.InjectGuidance) return null;
    let injected = '';
    let ok = false;
    try {
      [injected, ok] = await goApi.InjectGuidance(
        convId,
        text,
        (images || []).map((p) => ({ path: p.path, name: p.name })),
        (files || []).map((f) => ({ path: f.path, name: f.name, isDir: !!f.isDir }))
      );
    } catch {
      return null;
    }
    if (!ok || !injected) return null;
    /* commit 必须紧跟在 IPC 成功之后,且在 onGuide 返回前完成。 */
    commit(injected);
    return injected;
  },
  onGuideCommitted: (convId, injected, item) => {
    const attachCount = (item.images?.length || 0) + (item.files?.length || 0);
    const text = item.text;
    /* 引导属于「这一轮」而不是一轮新的用户输入:挂到该对话正在进行的那条 AI 回复上,
     * 在它的气泡内渲染成一行提示(见 MessageItem 的 msg-guides),不留独立用户气泡。 */
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) => {
        if (c.id !== convId) return c;
        const msgs = c.messages.slice();
        let target = -1;
        let fallback = -1;
        for (let i = msgs.length - 1; i >= 0; i--) {
          if (msgs[i].role === 'user') continue;
          if (fallback < 0) fallback = i;
          if (msgs[i].streaming) {
            target = i;
            break;
          }
        }
        if (target < 0) target = fallback;
        if (target < 0) return c;
        const note: GuideNote = {
          text,
          time: nowTime(),
          ts: Date.now(),
          /* key = 实际注入文本:终态事件带的是它,靠它把这条记录找回 */
          key: injected,
          ...(attachCount ? { attachCount } : {}),
        };
        msgs[target] = { ...msgs[target], guides: [...(msgs[target].guides || []), note] };
        return { ...c, messages: msgs };
      }),
    }));
    toastMsg(attachCount ? `引导已投递(含 ${attachCount} 个附件),模型下一次请求时生效` : '引导已投递,模型下一次请求时生效');
  },
});

/* ---------- 发送消息:确定目标会话后走 dispatchSend ---------- */
/** 真正发起一轮请求(不做排队判定;队列出队也走这里) */
const dispatchSend = (convId: string, text: string, images: PickedImage[], files: PickedFile[] = []) => {
  /* 同对话若还有残留流式(例如「立即发送」已先打断),确保其收尾;
   * 跨对话互不影响——其它对话的流式继续在后台执行。 */
  stopConvStream(convId);

  const prev = conversations.value.find((c) => c.id === convId);
  /* A1:早期对话已被压缩为摘要时直接复用——前端全量传历史 + compactedCount,
   * 截断只由后端 buildAgentMessages 做一次,避免双重截断丢历史。
   * 判定看 count 而非 summary:摘要生成失败时 count 依然有效(该段历史已丢弃)。 */
  const history = toHistory(prev?.messages || []);
  const compacted =
    prev?.compacted && prev.compacted.count > 0
      ? { summary: prev.compacted.summary || '', count: Math.min(prev.compacted.count, history.length) }
      : undefined;
  sendPrompt(convId, text, { appendUser: true, history, isFirst: !prev || prev.messages.length === 0, compacted, images, files });
};

/** 用户发送入口:对话正忙则排队,否则立即发送 */
const sendMessage = (raw: string) => {
  const text = raw.trim();
  if (!text) return;

  /* 待建新会话(pendingNewConv)→ 首条消息这一刻才真正建出对话,并带上期间改好的
   * 模型/思考强度/自动批准(见 pendingConv) */
  let convId = pendingNewConv() ? '' : (activeId.value as string);
  if (!convId) {
    const id = uid();
    const conv = makeConv(id, takePendingConv());
    convId = id;
    setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
  }

  /* 附件随消息一起入队/发送,输入区立即清空 */
  const images = pickedImages.value;
  const files = pickedFiles.value;
  clearAttachments();

  if (convBusy(convId)) {
    const pos = enqueueSend(convId, text, images, files);
    toastMsg(`已加入排队(第 ${pos} 条),本轮回复结束后自动发送`);
    return;
  }
  dispatchSend(convId, text, images, files);
};

/* ---------- 消息操作 ---------- */

/** 已发送消息里的附图(重新回答/重新生成时随请求重发:气泡里还显示着图,
 *  模型却看不到会造成割裂)。只需路径与文件名,dataUri 由后端按路径重读。 */
const imagesOf = (m: ChatMessage): PickedImage[] =>
  (m.images || []).map((i) => ({ path: i.path, name: i.name, dataUri: '', error: '' }));

/** 已发送消息里的文件/文件夹附件(重新回答/重新生成/继续时随请求重发,规则同图片)。 */
const filesOf = (m: ChatMessage): PickedFile[] =>
  (m.files || []).map((f) => ({ path: f.path, name: f.name, isDir: !!f.isDir }));

/** AI 消息:重新生成(删除该回复及其后,用其前一条用户消息重新请求) */
const regenerate = (convId: string, aiMsgId: string) => {
  stopConvStream(convId);
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === aiMsgId);
  if (idx < 0) return;
  let prompt = '';
  let userMsg: ChatMessage | undefined;
  for (let i = idx - 1; i >= 0; i--) {
    if (conv.messages[i].role === 'user') {
      prompt = conv.messages[i].text || '';
      userMsg = conv.messages[i];
      break;
    }
  }
  if (!prompt) return;
  const history = toHistory(conv.messages.slice(0, idx));
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId ? withMessagesChanged(c, c.messages.slice(0, idx)) : c
    ),
  }));
  sendPrompt(convId, prompt, {
    appendUser: false,
    history,
    isFirst: false,
    images: userMsg ? imagesOf(userMsg) : [],
    files: userMsg ? filesOf(userMsg) : [],
  });
};

/** 用户消息:重新回答(保留该用户消息,删除其后回复,重新请求) */
const reanswer = (convId: string, userMsgId: string) => {
  stopConvStream(convId);
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === userMsgId);
  if (idx < 0) return;
  const prompt = conv.messages[idx].text || '';
  if (!prompt) return;
  const history = toHistory(conv.messages.slice(0, idx + 1));
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId ? withMessagesChanged(c, c.messages.slice(0, idx + 1)) : c
    ),
  }));
  /* 附件随重发一起带上:气泡里还显示着图,模型却看不到会造成割裂 */
  sendPrompt(convId, prompt, {
    appendUser: false,
    history,
    isFirst: false,
    images: imagesOf(conv.messages[idx]),
    files: filesOf(conv.messages[idx]),
  });
};

/** 中断/异常后的「继续」:丢弃被中断的半截回复(含未跑完的工具轮次),
 *  用其前一条用户消息重新请求,复用完整对话上下文重跑本轮。
 *  不再像旧实现那样把半截内容拼进上下文再追加一条「继续」用户消息——
 *  那样会多占一轮消息、半截内容还可能把模型带偏,并顶到压缩阈值触发裁剪。
 *  仅对最后一条回复开放:其后已有新内容时重跑会让上下文错乱。 */
const continueReply = (convId: string, aiMsgId: string) => {
  stopConvStream(convId);
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === aiMsgId);
  if (idx < 0) return;
  if (idx !== conv.messages.length - 1) {
    toastMsg('这条回复之后已有新内容,无法继续;请用「重新生成」');
    return;
  }
  /* 前一条用户消息(用于附件重发;找不到说明是异常结构,引导用户走重新生成) */
  let userMsg: ChatMessage | undefined;
  for (let i = idx - 1; i >= 0; i--) {
    if (conv.messages[i].role === 'user') {
      userMsg = conv.messages[i];
      break;
    }
  }
  if (!userMsg) {
    toastMsg('找不到本轮的用户消息,无法继续;请用「重新生成」');
    return;
  }
  /* 历史 = 本轮之前的全部上下文 + 气泡里已完成的工具往返(原样交给模型);
   * prompt 留空:历史末尾已是 user(msg)或 tool,直接把这条序列重发,
   * 相当于「最后一次请求失败,手动重试」,不新增任何消息 */
  const history = [...toHistory(conv.messages.slice(0, idx)), ...resumeHistory(conv.messages[idx])];
  toastMsg('已重发被中断的那次请求,已完成的步骤保留');
  sendPrompt(convId, '', {
    appendUser: false,
    history,
    isFirst: false,
    images: imagesOf(userMsg),
    files: filesOf(userMsg),
    resumeMsgId: aiMsgId,
    loopOriginal: userMsg.text,
  });
};

/** 分叉到新对话:复制该消息(含)之前的内容到新会话并激活。
 *  工作区沿用源对话(ReuseWorkspace 登记同一路径)——分叉的目的是继承上下文继续工作,
 *  换一份空白工作区会让新对话读不到已有代码。 */
const forkFrom = (convId: string, aiMsgId: string) => {
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === aiMsgId);
  const base = idx >= 0 ? conv.messages.slice(0, idx + 1) : conv.messages.slice();
  const id = uid();
  /* 分叉与源对话共享同一个仓库,headCommit 其实解析得到;但它指向的是源对话某轮之后的状态,
   * 在分叉对话里点「回退到此回复」会把共享工作区的代码也一起回退(源对话跟着变)。
   * 复制消息时剔除它,分叉对话里的回退就只截断消息、不动代码。 */
  const forked = base.map((m) => {
    const copy = { ...m };
    delete copy.headCommit;
    return copy;
  });
  const newConv = makeConv(id, {
    title: conv.title,
    summary: conv.summary,
    messages: forked,
    workspace: conv.workspace || '',
  });
  setChat((s) => ({ conversations: [newConv, ...s.conversations], activeId: id }));
  const go = window.go;
  if (go?.main?.App?.ReuseWorkspace) {
    go.main.App.ReuseWorkspace(id, conv.id)
      .then((path: string) => {
        if (path) patchConv(id, { workspace: path });
      })
      .catch(() => undefined);
  } else {
    /* 预览模式等无宿主时退化为新建默认工作区 */
    ensureConvWorkspace(id);
  }
  toastMsg('已分叉到新对话(沿用原工作区)');
};

/* ---------- 回退到此回复(气泡操作) ---------- */

/** 待确认的回退目标(气泡按钮 → 确认浮层 → 执行) */
const pendingRevert = ref<{ convId: string; msgId: string; later: number; hasCode: boolean } | null>(null);

/** 气泡「回退到此回复」:先确认(会丢弃该回复之后的内容与代码改动) */
const askRevertToMsg = (convId: string, msgId: string) => {
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === msgId);
  if (idx < 0) return;
  const msg = conv.messages[idx];
  const later = conv.messages.length - idx - 1;
  if (later === 0 && !msg.headCommit) {
    toastMsg('已经是最后一条回复,无需回退');
    return;
  }
  pendingRevert.value = { convId, msgId, later, hasCode: Boolean(msg.headCommit) };
};

/** 执行回退:工作区代码回到该回复完成时的版本 + 对话截断到该消息(含) */
const doRevertToMsg = async () => {
  const p = pendingRevert.value;
  pendingRevert.value = null;
  if (!p) return;
  stopConvStream(p.convId);
  const conv = conversations.value.find((c) => c.id === p.convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === p.msgId);
  if (idx < 0) return;
  const head = conv.messages[idx].headCommit;
  let codeOk = false;
  let codeInfo = '';
  if (head && window.go?.main?.App?.RevertWorkspaceCode) {
    try {
      const res = await window.go.main.App.RevertWorkspaceCode(p.convId, head);
      codeOk = res.ok;
      if (!res.ok && res.error) toastMsg(`代码未回退:${res.error}`);
      if (res.ok) {
        const parts: string[] = [];
        if (res.restored) parts.push(`${res.restored} 个文件写回`);
        if (res.deleted) parts.push(`${res.deleted} 个文件删除`);
        if (parts.length) codeInfo = ` · ${parts.join(' / ')}`;
      }
    } catch {
      codeOk = false;
    }
  }
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === p.convId ? withMessagesChanged(c, c.messages.slice(0, idx + 1)) : c
    ),
  }));
  toastMsg(codeOk ? `已回退到此回复(对话 + 工作区代码${codeInfo})` : '已回退对话到此回复(该回复没有对应的代码版本)');
};

/** 编辑消息文本(段模型:重建为单一正文段,保留其他字段) */
const editMsgText = (convId: string, msgId: string, text: string) => {
  patchMsg(convId, msgId, {
    text,
    blocks: undefined,
    segments: [{ type: 'text', id: 'text-edited', text, open: false }],
  });
};

/** 编辑中的目标(非空即打开编辑弹层);表单状态放在 App 层,
 *  避免虚拟滚动把消息组件卸载时丢掉草稿 */
const editTarget = ref<{ convId: string; msgId: string; text: string } | null>(null);

/** 点气泡上的「编辑」:打开弹层 */
const openEditMsg = (convId: string, msgId: string, text: string) => {
  editTarget.value = { convId, msgId, text };
};

/** 弹层保存:写回消息并关闭 */
const saveEditMsg = (text: string) => {
  const t = editTarget.value;
  editTarget.value = null;
  if (!t) return;
  editMsgText(t.convId, t.msgId, text);
};

/** 删除单条消息 */
const deleteMsg = (convId: string, msgId: string) => {
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId ? withMessagesChanged(c, c.messages.filter((m) => m.id !== msgId)) : c
    ),
  }));
};

/* ---------- 模型 / 思考 ---------- */
/** 切换当前对话使用的模型:与思考强度一致,只写入当前对话(其他对话各自保持自己的模型)。
 *  启动默认新会话尚未真正创建(pendingNewConv)时只把选择记进 pendingConv,不建对话。 */
const changeModel = (name: string) => {
  if (pendingNewConv()) {
    pendingConv.value = { ...pendingConv.value, model: name || undefined };
    toastMsg(name ? `新对话模型已切换为 ${name}` : '新对话已改用默认模型');
    return;
  }
  const convId = activeId.value as string;
  patchConv(convId, { model: name || undefined });
  /* 通知 Go 端:工具调用循环可能还在跑,引擎会在下一次模型请求前改用新模型
   * (只改前端状态的话,这条回复剩余的轮次仍会继续打旧模型)。空模型名表示恢复
   * 默认,此时传实际生效的模型名,后端才知道该换成谁。 */
  const effectiveModel = name || settings.value.defaultModel || modelOptions.value[0] || '';
  window.go?.main?.App?.SetConversationModel?.(convId, effectiveModel);
  toastMsg(name ? `该对话模型已切换为 ${name}` : '该对话已改用默认模型');
};

const changeThinking = (level: ThinkingLevel) => {
  /* 只对当前对话生效:写入对话自身的思考强度,不影响其他对话与「新对话默认」。
   * 启动默认新会话尚未真正创建(pendingNewConv)时只把选择记进 pendingConv,不建对话。 */
  if (pendingNewConv()) {
    pendingConv.value = { ...pendingConv.value, thinking: level };
  } else {
    const convId = activeId.value as string;
    patchConv(convId, { thinking: level });
    /* 通知 Go 端:协同 agent「跟随主对话思考强度」要在后端读到它(同模型切换一路);
     * 未真正创建的会话不必通知,首次 StartStream 会带上当时的档位 */
    window.go?.main?.App?.SetConversationThinking?.(convId, level);
  }
  /* 提示文案用当前模型的档位说法(例如「开启思考」「跟随默认」),取不到时用通用标签 */
  const label =
    thinkingCaps.value?.options.find((o) => o.value === level)?.label ||
    THINKING_LEVELS.find((o) => o.value === level)?.label ||
    level;
  toastMsg(`该对话思考强度已设为:${label}`);
};

/* ---------- 自动批准(仅当前对话) ---------- */
/** 切换当前对话的「自动批准」开关:勾选后自动同意所有审批项(工具授权自动允许、
 *  循环检测自动继续),AI 提问则进入 5 分钟倒计时后自动跳过。
 *  与思考强度一致:仅写入当前对话,不影响其他对话;未真正创建会话时记进 pendingConv。 */
import { loopPresets, loopPresetKey } from './loopPresets';
provide(loopPresetKey, {
  current: computed(() => loopPresets.find(p => p.level === settings.value.loopLevel)?.name ?? ''),
  apply: ({ level, loopRounds }) => {
    void persistSettings({ ...settings.value, loopLevel: level, loopRounds });
  },
});
const changeLoopMode = (loopMode: boolean) => {
  if (pendingNewConv()) pendingConv.value = { ...pendingConv.value, loopMode };
  else if (activeId.value) patchConv(activeId.value, { loopMode });
};
const changeAutoApprove = (on: boolean) => {
  if (pendingNewConv()) {
    pendingConv.value = { ...pendingConv.value, autoApprove: on };
    toastMsg(on ? '新对话已开启自动批准:审批项自动同意,AI 提问 5 分钟后自动跳过' : '新对话已关闭自动批准');
    return;
  }
  const convId = activeId.value as string;
  patchConv(convId, { autoApprove: on });
  /* 关闭时终止所有进行中的表单自动跳过倒计时(恢复手动填写);
   * 开启时若当前已有待填写表单,立即开始 5 分钟倒计时 */
  if (on) {
    const pending = formAsks.value[convId];
    if (pending) startFormAutoSkip(pending.callId);
  } else {
    stopAllFormAutoSkips();
  }
  toastMsg(on ? '该对话已开启自动批准:审批项自动同意,AI 提问 5 分钟后自动跳过' : '该对话已关闭自动批准');
};

/* ---------- 工具权限确认(ask 模式) ---------- */
const answerToolAsk = (callId: string, allow: boolean) => {
  removeToolAskByCallId(callId);
  window.go?.main?.App?.AnswerToolAsk(callId, allow).catch(() => undefined);
};

/* ---------- 表单提问(ask_user) ---------- */
const answerForm = (callId: string, answers: string) => {
  removeFormAskByCallId(callId);
  window.go?.main?.App?.AnswerForm(callId, answers).catch(() => undefined);
};
const cancelForm = (callId: string, answers: string) => {
  removeFormAskByCallId(callId);
  /* 取消也回传已填内容(载荷里 cancelled=true),Go 端渲染成「未确认」说明交给模型 */
  window.go?.main?.App?.AnswerForm(callId, answers || '').catch(() => undefined);
};

/* ---------- 附件 ---------- */

/** 由「待建新会话」槽('')落地出来的对话 id:输入区据此把半句话草稿搬到新对话的槽位上
 *  (对话真的建出来了,draftKey 会从 '' 变成这个 id;不搬的话用户刚打的正文就没了) */
const pendingDraftTakeover = ref('');

/** 取当前对话 id;会话尚未真正创建时先创建一条(附件要落到该对话的附件目录下)。 */
const ensureActiveConv = (): string => {
  if (pendingNewConv()) {
    const id = uid();
    setChat((s) => ({ conversations: [makeConv(id, takePendingConv()), ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
    pendingDraftTakeover.value = id;
    return id;
  }
  return activeId.value as string;
};


/** 保存附件到用户选择位置 */
const saveAttachment = async (path: string): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.SaveAttachment || !active.value) return;
  try {
    const saved = await go.main.App.SaveAttachment(active.value.id, path);
    if (saved) toastMsg(`已保存到 ${saved}`);
  } catch {
    toastMsg('附件保存失败');
  }
};

/** 打开交付文件所在位置(工作区外文件:本来就在用户磁盘上,定位即可) */
const revealAttachment = async (path: string): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.RevealInExplorer) return;
  try {
    const err = await go.main.App.RevealInExplorer(path);
    if (err) toastMsg(err);
  } catch {
    toastMsg('打开所在位置失败');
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

/** 获取附件 HTML 的本地预览 URL(相对资源可加载;失败返回 null) */
const readInlineHtml = async (path: string): Promise<string | null> => {
  const go = window.go;
  if (!go?.main?.App?.ReadInlineHtml || !active.value) return null;
  try {
    const r = await go.main.App.ReadInlineHtml(active.value.id, path);
    if (r?.error) {
      toastMsg(`预览失败:${r.error}`);
      return null;
    }
    return r?.content || null;
  } catch {
    return null;
  }
};

/** 把一批展示附件整体另存为一个文件夹 */
const saveBatchFolder = async (group: string, paths: string[]): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.SaveBatchFolder || !active.value) return;
  try {
    const res = await go.main.App.SaveBatchFolder(active.value.id, group, paths);
    if (res.error) {
      if (res.error !== '已取消') toastMsg(res.error);
    } else {
      toastMsg(`已保存到 ${res.path}`);
    }
  } catch {
    toastMsg('保存文件夹失败');
  }
};


/* ---------- 打开工作区(逻辑见 composables/useWorkspaceOpeners) ---------- */
const { workspaceOpeners, activeOpener, loadWorkspaceOpeners, openWorkspaceWith, openWorkspaceInExplorer } =
  useWorkspaceOpeners({
    active: () => active.value,
    onNotify: (msg) => toastMsg(msg),
    onWorkspaceOpened: (convId, path) => patchConv(convId, { workspace: path }),
  });

/* ---------- 设置面板的 MCP / 技能回调 ---------- */
const refreshMCP = async (): Promise<WailsMCPStatus[]> => {
  const go = window.go;
  if (!go?.main?.App?.RefreshMCP) {
    throw new Error('浏览器预览模式不支持 MCP');
  }
  return go.main.App.RefreshMCP();
};

const fetchModels = async (baseURL: string, apiKey: string): Promise<string[]> => {
  const go = window.go;
  if (!go?.main?.App?.FetchModels) {
    throw new Error('浏览器预览模式不支持拉取模型,请运行 wails dev 后使用');
  }
  const res = await go.main.App.FetchModels({ baseURL, apiKey });
  if (res.error) throw new Error(res.error);
  return res.models;
};

const listSkills = async () => {
  const go = window.go;
  if (!go?.main?.App?.ListSkills) {
    throw new Error('浏览器预览模式不支持技能');
  }
  return go.main.App.ListSkills();
};

const defaultSkillDir = async (): Promise<string> => {
  const go = window.go;
  return go?.main?.App?.DefaultSkillDir ? go.main.App.DefaultSkillDir() : '';
};

const browseFolder = async (): Promise<string | null> => {
  const go = window.go;
  if (!go?.main?.App?.SelectDirectory) return null;
  const dir = await go.main.App.SelectDirectory();
  return dir || null;
};

/** 在系统资源管理器中打开指定目录(技能目录路径点击) */
const openSkillDir = (path: string): void => {
  const go = window.go;
  go?.main?.App?.OpenDirInExplorer?.(path);
};

/* ---------- 设置面板的提示词片段回调 ---------- */
const listPrompts = async (): Promise<PromptInfo[]> => {
  const go = window.go;
  if (!go?.main?.App?.ListPrompts) {
    throw new Error('浏览器预览模式不支持编辑提示词,请运行 wails dev 后使用');
  }
  return go.main.App.ListPrompts();
};

const savePrompt = async (key: string, text: string): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.SavePrompt) throw new Error('浏览器预览模式不支持编辑提示词');
  await go.main.App.SavePrompt(key, text);
};

const resetPrompt = async (key: string): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.ResetPrompt) throw new Error('浏览器预览模式不支持编辑提示词');
  await go.main.App.ResetPrompt(key);
};

const previewPrompt = async (key: string, text: string): Promise<string> => {
  const go = window.go;
  if (!go?.main?.App?.PreviewPrompt) throw new Error('浏览器预览模式不支持编辑提示词');
  return go.main.App.PreviewPrompt(key, text);
};

/** 把全部生效片段导出成一份完整文件(整份编辑用),返回文件路径 */
const exportPrompts = async (): Promise<string> => {
  const go = window.go;
  if (!go?.main?.App?.ExportPrompts) throw new Error('浏览器预览模式不支持导出提示词');
  return go.main.App.ExportPrompts();
};

/** 提示词片段目录(%AppData%\Felix\prompts):设置面板展示与「打开目录」用 */
const promptDir = ref('');
const loadPromptDir = async (): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.PromptDir) return;
  promptDir.value = await go.main.App.PromptDir();
};
loadPromptDir();

/* ---------- 全局快捷键 ---------- */
const onKeyB = (e: KeyboardEvent) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b') {
    e.preventDefault(); // 阻止浏览器默认加粗
    setSidebarCollapsed((v) => !v);
  }
};

/** 新建会话(Ctrl+N)、打开设置(Ctrl+,);输入框内不触发,避免误开/误丢输入内容 */
const onGlobalKey = (e: KeyboardEvent) => {
  const mod = e.ctrlKey || e.metaKey;
  if (!mod || e.shiftKey || e.altKey) return;
  const t = e.target as HTMLElement | null;
  if (t && t.closest('input, textarea, select, [contenteditable]')) return;
  if (e.key.toLowerCase() === 'n') {
    e.preventDefault();
    newConv();
  } else if (e.key === ',') {
    e.preventDefault();
    settingsOpen.value = !settingsOpen.value;
  }
};

/** 自定义快捷键(打开/关闭设置;默认 Ctrl+Alt+K) */
const onCustomKey = (e: KeyboardEvent) => {
  const sc = settings.value.settingsShortcut;
  if (!sc?.code) return;
  if (e.code !== sc.code) return;
  if (
    !!e.ctrlKey !== !!sc.ctrl ||
    !!e.altKey !== !!sc.alt ||
    !!e.shiftKey !== !!sc.shift ||
    !!e.metaKey !== !!sc.meta
  )
    return;
  /* 输入框内不触发,避免打字/编辑时误开设置 */
  const t = e.target as HTMLElement | null;
  if (t && t.closest('input, textarea, select, [contenteditable]')) return;
  e.preventDefault();
  settingsOpen.value = !settingsOpen.value;
};

/** 顶层确认弹层的 Esc 关闭(这些弹层不是独立组件,只有遮罩上的 v-dismiss):
 *  Esc 等价于点「取消」,与其余 16 个组件的弹层口径一致。按显示层级从高到低取第一个开着的。
 *  promoteTarget 的关闭走 closePromote(正在搬目录时不允许关)。 */
const onConfirmEsc = (e: KeyboardEvent) => {
  if (e.key !== 'Escape') return;
  if (closeConfirm.value) {
    e.preventDefault();
    closeCloseConfirm();
  } else if (exeConfirmPath.value) {
    e.preventDefault();
    closeExeConfirm();
  } else if (promoteTarget.value) {
    e.preventDefault();
    closePromote();
  } else if (pendingDelete.value) {
    e.preventDefault();
    pendingDelete.value = null;
  } else if (pendingRevert.value) {
    e.preventDefault();
    pendingRevert.value = null;
  }
};

/* 拖入文件时阻止 WebView 默认导航(其余默认行为不受影响) */
const preventFileNav = (e: DragEvent) => {
  const types = e.dataTransfer?.types;
  if (!types || !Array.from(types).includes('Files')) return;
  e.preventDefault();
};

onMounted(() => {
  window.addEventListener('keydown', onKeyB);
  window.addEventListener('keydown', onGlobalKey);
  window.addEventListener('keydown', onCustomKey);
  window.addEventListener('keydown', onConfirmEsc);
  /* 整窗兜底:阻止 WebView 把拖入的文件当成导航目标(否则拖到输入区以外的地方
   * 会直接跳去打开该文件、界面变空白)。只 preventDefault,不阻断事件传播,
   * 宿主 wails:file-drop 与输入区的高亮/分流都不受影响。 */
  window.addEventListener('dragover', preventFileNav);
  window.addEventListener('drop', preventFileNav);
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeyB);
  window.removeEventListener('keydown', onGlobalKey);
  window.removeEventListener('keydown', onCustomKey);
  window.removeEventListener('keydown', onConfirmEsc);
  window.removeEventListener('dragover', preventFileNav);
  window.removeEventListener('drop', preventFileNav);
  /* 应用卸载:清掉表单自动跳过倒计时(避免离开后的定时器泄漏) */
  stopAllFormAutoSkips();
});

/* ---------- 侧栏拖拽 ---------- */
const startResize = (e: PointerEvent) => {
  e.preventDefault();
  const startX = e.clientX;
  const startW = sidebarW.value;
  dragging.value = true;
  const onMove = (ev: PointerEvent) => {
    const w = Math.max(MIN_W, Math.min(MAX_W, startW + ev.clientX - startX));
    setSidebarW(w);
  };
  const onUp = () => {
    dragging.value = false;
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
  };
  window.addEventListener('pointermove', onMove);
  window.addEventListener('pointerup', onUp);
};

/* ---------- 临时对话 → 永久对话 ----------
 * 临时对话的工作区在 %AppData%\Felix\workspace\<对话id>(应用自建的临时目录,删对话会连带删掉),
 * 「转为永久对话」就是把它搬出这个根目录并起一个有意义的文件夹名(Go 端 PromoteWorkspace):
 *  - 原地重命名:搬进 Felix 自己的持久目录 %AppData%\Felix\projects\<名字>;
 *  - 移动并重命名:再选一个目标目录,搬成 <目标目录>\<名字>。
 * 两种方式都不改文件夹里的内容;新名字同时作为对话标题(标记 titleEdited,免得被自动标题盖回去)。 */
const promoteTarget = ref<{
  id: string;
  title: string;
  workspace: string;
  name: string;
  error: string;
  busy: boolean;
} | null>(null);

/** 打开「转为永久对话」弹层(右键菜单项触发) */
const startPromote = (id: string) => {
  const c = conversations.value.find((x) => x.id === id);
  if (!c) return;
  promoteTarget.value = {
    id,
    title: c.title || '新对话',
    workspace: c.workspace || '',
    name: (c.title || '').trim() || '新对话',
    error: '',
    busy: false,
  };
};

/** 关闭弹层(正在搬目录时不关:中途收起会让用户看不到成败) */
const closePromote = () => {
  if (promoteTarget.value?.busy) return;
  promoteTarget.value = null;
};

/** 提交转换:destParent 为空 = 原地重命名,非空 = 移动并重命名(调用方先选好目录) */
const submitPromote = async (destParent: string) => {
  const p = promoteTarget.value;
  if (!p || p.busy) return;
  const name = p.name.trim();
  if (!name) {
    p.error = '请输入新的名称';
    return;
  }
  const api = window.go?.main?.App?.PromoteWorkspace;
  if (!api) {
    p.error = '浏览器预览模式不支持该操作';
    return;
  }
  p.error = '';
  p.busy = true;
  try {
    const res = await api(p.id, name, destParent);
    if (res.error) {
      if (promoteTarget.value) {
        promoteTarget.value.error = res.error;
        promoteTarget.value.busy = false;
      }
      return;
    }
    patchConv(p.id, { workspace: res.path, title: baseNameOf(res.path) || name, titleEdited: true });
    promoteTarget.value = null;
    toastMsg('已转为永久对话');
  } catch (e) {
    if (promoteTarget.value) {
      promoteTarget.value.error = '转换失败:' + String(e);
      promoteTarget.value.busy = false;
    }
  }
};

/** 原地重命名(不选目录,放进应用自己的持久目录) */
const promoteInPlace = () => void submitPromote('');

/** 移动并重命名:先弹目录选择框,选好再提交(取消则什么都不做) */
const promoteMove = async () => {
  const p = promoteTarget.value;
  if (!p || p.busy) return;
  const sel = window.go?.main?.App?.SelectDirectory;
  if (!sel) return;
  const dir = await sel();
  if (!dir) return;
  await submitPromote(dir);
};

/* 主题切换(由 TopBar 触发) */
const toggleTheme = () =>
  persistSettings({ ...settings.value, theme: settings.value.theme === 'dark' ? 'light' : 'dark' });
</script>

<template>
  <TopBar
    :theme="settings.theme"
    :workspace="workspaceName"
    :on-toggle-theme="toggleTheme"
    :on-settings="() => (settingsOpen = true)"
    :on-search="() => (searchOpen = true)"
  />
  <SearchOverlay
    v-if="searchOpen"
    :query="searchQuery"
    :scope="searchScope"
    :hits="searchHits"
    :on-query="(q: string) => (searchQuery = q)"
    :on-scope="(s: 'current' | 'all') => (searchScope = s)"
    :on-select="jumpToSearchHit"
    :on-close="() => (searchOpen = false)"
  />
  <div class="relative flex-1 flex min-h-0">
    <template v-if="!sidebarCollapsed">
      <Sidebar
        :conversations="conversations"
        :active-id="activeId"
        :waitingIds="waitingConvIds"
        :done-ids="doneConvIds"
        :mode="historyMode"
        :workspace-root="workspaceRoot"
        :keep-empty-groups="settings.keepEmptyGroups"
        :settings-loaded="settingsLoaded"
        :style="{ width: sidebarW + 'px' }"
        :on-open-folder="() => void openFolder()"
        :on-select="selectConv"
        :on-new="newConv"
        :on-delete="deleteConv"
        :on-rename="renameConv"
        :on-pin="togglePinConv"
        :on-promote="startPromote"
        :on-mode="(m: HistoryMode) => setHistoryMode(m)"
        :on-new-in-project="newConvInWorkspace"
      />
      <div
        class="sidebar-resizer"
        :class="{ 'is-dragging': dragging }"
        :style="{ left: sidebarW + 'px' }"
        @pointerdown="startResize"
        title="拖拽调整宽度"
      >
        <span class="sidebar-resizer-line"></span>
      </div>
    </template>
    <ChatPane
      ref="chatPaneRef"
      :conv-id="active ? active.id : ''"
      :title="active ? active.title : '新对话'"
      :model="model"
      :model-options="modelOptions"
      :messages="active ? active.messages : []"
      :thinking="convThinking"
      :thinking-caps="thinkingCaps"
      :streaming="activeConvStreaming"
      :align-target="alignTarget"
      :stream-rate="streamRate"
      :tok-rate="activeTokRate"
      :live-tok-rate="activeLiveTokRate"
      :sidebar-collapsed="sidebarCollapsed"
      :send-shortcut="settings.sendShortcut"
      :draft-takeover="pendingDraftTakeover"
      :on-toggle-sidebar="() => setSidebarCollapsed((v) => !v)"
      :on-new-in-workspace="newConvInWorkspace"
      :workspace="active ? active.workspace || '' : ''"
      :workspace-openers="workspaceOpeners"
      :workspace-opener="activeOpener"
      :on-load-workspace-openers="loadWorkspaceOpeners"
      :on-open-workspace-with="openWorkspaceWith"
      :on-model-change="changeModel"
      :on-thinking-change="changeThinking"
      :on-load-caps="fetchThinkingCaps"
      :loop-mode="!!(pendingNewConv() ? pendingConv.loopMode : active?.loopMode)"
      :on-loop-change="changeLoopMode"
      :auto-approve="activeAutoApprove"
      :on-auto-approve-change="changeAutoApprove"
      :on-send="sendMessage"
      :on-stop="() => { if (activeId) stopConvStream(activeId); }"
      :queued="activeId ? queuedFor(activeId) : []"
      :on-guide-queued="(queueId: string) => { if (activeId) guideQueued(activeId, queueId); }"
      :on-update-queued="(queueId: string, text: string) => (activeId ? updateQueued(activeId, queueId, text) : false)"
      :on-remove-queued="(queueId: string) => { if (activeId) removeQueued(activeId, queueId); }"
      :on-attach="pickAttachments"
      :attachments="pickedImages"
      :on-remove-attachment="removePickedImage"
      :files="pickedFiles"
      :attach-order="attachOrder"
      :on-remove-file="removePickedFile"
      :on-paste-files="pasteClipboardFiles"
      :on-paste-text="attachPastedText"
      :on-drop-paths="handleDroppedPaths"
      :on-paste-images="addPastedImages"
      :on-save-attachment="(path: string) => void saveAttachment(path)"
      :on-reveal-attachment="(path: string) => void revealAttachment(path)"
      :on-read-attachment="readAttachment"
      :on-read-inline-html="readInlineHtml"
      :on-save-folder="(group: string, paths: string[]) => void saveBatchFolder(group, paths)"
      :tool-ask="activeToolAsk"
      :on-answer-tool-ask="answerToolAsk"
      :form-ask="activeFormAsk"
      :form-countdown="activeFormCountdown"
      :on-form-interact="onFormInteract"
      :on-answer-form="answerForm"
      :on-cancel-form="cancelForm"
      :on-regenerate="regenerate"
      :on-revert-here="askRevertToMsg"
      :on-fork="forkFrom"
      :on-start-edit="openEditMsg"
      :on-delete-msg="deleteMsg"
      :on-reanswer="reanswer"
      :on-continue="continueReply"
      :on-open-path="openPath"
      :on-compress-context="compressContext"
      :compact-run="activeCompactRun"
      :on-cancel-compact="cancelCompact"
      :on-inspect-context="inspectContext"
      :on-inspect-context-detail="inspectContextDetail"
      :on-compact-history="compactHistory"
    />
  </div>
  <StatusBar
    :model="model"
    :message-count="active ? active.messages.length : 0"
    :group="active ? active.group : ''"
    :has-conversation="!!active"
    :workspace="active?.workspace || ''"
    :usage="active?.usage"
    :model-contexts="settings.modelContexts"
    :compress-threshold="settings.compressThreshold"
    :ctx-budget="activeCtxBudget"
    :compact-run="activeCompactRun"
    :on-cancel-compact="cancelCompact"
    :bg-tasks="bgTasks"
    :bg-running-count="bgRunningCount"
    :bg-busy-id="bgBusyId"
    :bg-error="bgError"
    :on-kill-bg-task="killBgTask"
    :plan="plan"
    :conv-id="active?.id || ''"
    :collab-live="collabLive"
    :collab-total="collabTotal"
    :collab-wait="collabWait"
    :collab-usage="collabUsage"
    :on-open-workspace="openWorkspaceInExplorer"
  />
  <Toast :message="toast" :seq="toastSeq" />

  <!-- 设置(懒加载:外层 v-if 控制,仅在打开时创建并拉取 chunk) -->
  <SettingsModal
    v-if="settingsOpen"
    :open="settingsOpen"
    :initial="settings"
    :onClose="() => (settingsOpen = false)"
    :onSave="persistSettings"
    :onFetchModels="fetchModels"
    :onRefreshMCP="refreshMCP"
    :onListSkills="listSkills"
    :onDefaultSkillDir="defaultSkillDir"
    :onBrowseFolder="browseFolder"
    :onOpenDir="openSkillDir"
    :onListPrompts="listPrompts"
    :onSavePrompt="savePrompt"
    :onResetPrompt="resetPrompt"
    :onPreviewPrompt="previewPrompt"
    :onExportPrompts="exportPrompts"
    :promptDir="promptDir"
     :onToggleMobileWeb="(enabled) => UpdateMobileWeb(enabled)"
    :onMobileWebStatus="GetMobileWebStatus"
    :onRetryMobileWebFirewall="RetryMobileWebFirewall"
  />
  <!-- 气泡路径点击:文本预览弹层 -->
  <TextPreviewDialog
    v-if="textPreview"
    :title="textPreview.title"
    :content="textPreview.content"
    :truncated="textPreview.truncated"
    :on-close="() => closeTextPreview()"
  />
  <!-- 编辑回复内容:弹层(懒加载,仅在打开时挂载) -->
  <EditMessageModal
    v-if="editTarget"
    :text="editTarget.text"
    :on-close="() => (editTarget = null)"
    :on-save="saveEditMsg"
  />

  <!-- 回退到此回复:确认(其后的对话与代码改动都会丢弃) -->
  <div v-if="pendingRevert" class="overlay" v-dismiss="() => (pendingRevert = null)">
    <div class="dialog w-[440px]" @click.stop>
      <div class="dialog-head">
        <span>回退到此回复</span>
        <button class="icon-btn" aria-label="关闭" @click="pendingRevert = null">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="confirm-body">
          <p class="confirm-text">
            <template v-if="pendingRevert.later > 0">
              这条回复之后的 <strong>{{ pendingRevert.later }} 条消息</strong>会被删除,
            </template>
            <template v-else>当前已是最后一条回复,</template>
            <template v-if="pendingRevert.hasCode">
              工作区里已被版本跟踪的文件同时回退到这条回复完成时的状态,之后的文件改动
              <strong>无法恢复</strong>(未跟踪的文件,如 <code>node_modules/</code>、<code>.env</code> 等不受影响)。
            </template>
            <template v-else>
              该回复没有对应的代码版本,<strong>只回退对话</strong>(工作区文件不动)。
            </template>
          </p>
        </div>
        <div class="confirm-foot">
          <button class="btn-outline" @click="pendingRevert = null">取消</button>
          <button class="btn-danger" @click="() => void doRevertToMsg()">仍要回退</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 临时对话 → 永久对话:原地重命名(放进 Felix 自己的持久目录) 或 移动并重命名(自选目录) -->
  <div v-if="promoteTarget" class="overlay" v-dismiss="closePromote">
    <div class="dialog w-[460px]" @click.stop>
      <div class="dialog-head">
        <span>转为永久对话</span>
        <button class="icon-btn" aria-label="关闭" :disabled="promoteTarget.busy" @click="closePromote">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="confirm-body">
          <p class="confirm-text">
            「{{ promoteTarget.title }}」现在是<strong>临时对话</strong>:工作区放在应用自己的临时目录里
            (<code>{{ promoteTarget.workspace || '尚未创建' }}</code>),删除对话会把它一并删掉。
            转为永久对话会把这个文件夹搬出来并改成下面这个名字(内容不变,新名字同时作为对话标题)。
          </p>
          <input
            v-model="promoteTarget.name"
            class="qs-input"
            type="text"
            maxlength="120"
            placeholder="新的文件夹名 / 对话名"
            aria-label="新名称"
            :disabled="promoteTarget.busy"
            @keydown.enter.prevent="promoteInPlace"
          />
          <p class="confirm-text text-[12px]">
            <strong>原地重命名</strong>:搬进 Felix 自己的持久目录(%AppData%\Felix\projects\&lt;名字&gt;);
            <strong>移动并重命名</strong>:另选一个目录,搬成 &lt;所选目录&gt;\&lt;名字&gt;。
          </p>
          <p v-if="promoteTarget.error" class="text-[12.5px] text-error">{{ promoteTarget.error }}</p>
        </div>
        <div class="confirm-foot">
          <button class="btn-outline" :disabled="promoteTarget.busy" @click="closePromote">取消</button>
          <button class="btn-outline" :disabled="promoteTarget.busy" @click="() => void promoteMove()">
            移动并重命名…
          </button>
          <button class="btn-solid" :disabled="promoteTarget.busy" @click="promoteInPlace">
            {{ promoteTarget.busy ? '转换中…' : '原地重命名' }}
          </button>
        </div>
      </div>
    </div>
  </div>

  <!-- 删除对话:内置工作区里还有文件时确认(删除会一并删掉工作内容) -->
  <div v-if="pendingDelete" class="overlay" v-dismiss="() => (pendingDelete = null)">
    <div class="dialog w-[440px]" @click.stop>
      <div class="dialog-head">
        <span>删除对话</span>
        <button class="icon-btn" aria-label="关闭" @click="pendingDelete = null">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="confirm-body">
          <p class="confirm-text">
            「{{ pendingDelete.title }}」的内置工作区里还有
            <strong>{{ pendingDelete.impact.files }}{{ pendingDelete.impact.truncated ? '+' : '' }} 个文件</strong
            >,删除对话会一并删除这些工作内容,<strong>无法恢复</strong>。
          </p>
          <code
            class="block px-2.5 py-2 font-mono text-[12px] break-all bg-[var(--bg-soft,rgba(128,128,128,0.06))] border border-border rounded-ctrl"
            >{{ pendingDelete.impact.path }}</code
          >
        </div>
        <div class="confirm-foot">
          <button class="btn-outline" @click="pendingDelete = null">取消</button>
          <button class="btn-danger" @click="confirmDeleteConv">仍要删除</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 气泡路径点击:exe 二次确认 -->
  <div v-if="exeConfirmPath" class="overlay" v-dismiss="closeExeConfirm">
    <div class="dialog w-[420px]" @click.stop>
      <div class="dialog-head">
        <span>确认运行可执行程序</span>
        <button class="icon-btn" aria-label="关闭" @click="closeExeConfirm()">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="confirm-body">
          <p class="confirm-text">点击的路径是可执行程序,运行前请确认其来源可信:</p>
          <code
            class="block px-2.5 py-2 font-mono text-[12px] break-all bg-[var(--bg-soft,rgba(128,128,128,0.06))] border border-border rounded-ctrl"
            >{{ exeConfirmPath }}</code
          >
        </div>
        <div class="confirm-foot">
          <button class="btn-outline" @click="closeExeConfirm()">取消</button>
          <button class="btn-solid" @click="() => void confirmRunExe()">确认运行</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 关闭保护:还有任务在跑时二次确认,防止误关窗口打断进行中的工作 -->
  <div v-if="closeConfirm" class="overlay" v-dismiss="closeCloseConfirm">
    <div class="dialog w-[440px]" @click.stop>
      <div class="dialog-head">
        <span>仍有任务在进行</span>
        <button class="icon-btn" aria-label="关闭" @click="closeCloseConfirm()">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="confirm-body">
          <p class="confirm-text">
            关闭程序会立即中断下面这些任务,<strong>已生成的内容会保留</strong>,但不会再继续:
          </p>
          <ul class="confirm-list">
            <li v-if="closeConfirm.streams > 0">{{ closeConfirm.streams }} 个对话正在生成回复</li>
            <li v-if="closeConfirm.bgTasks > 0">
              {{ closeConfirm.bgTasks }} 个后台任务正在运行(关闭时会一并终止)
            </li>
          </ul>
          <p class="confirm-text">确定要现在关闭吗?</p>
        </div>
        <div class="confirm-foot">
          <button class="btn-outline" @click="closeCloseConfirm()">取消</button>
          <button class="btn-danger" @click="confirmCloseAnyway">仍然关闭</button>
        </div>
      </div>
    </div>
  </div>
</template>
