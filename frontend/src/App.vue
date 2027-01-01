<script setup lang="ts">
/* 根组件:装配界面与会话状态,分派宿主事件和流式请求。 */
import { provide, ref, computed, watch, watchEffect, onMounted, onBeforeUnmount, nextTick, defineAsyncComponent, type Ref } from 'vue';
import {
  refreshMCP, fetchModels, listSkills, defaultSkillDir, browseFolder, openSkillDir,
  listPrompts, savePrompt, resetPrompt, previewPrompt, exportPrompts,
} from './utils/settingsHost';
import { useMessageReplay } from './composables/useMessageReplay';
import { useGlobalShortcuts } from './composables/useGlobalShortcuts';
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
import { useStreamRequest } from './composables/useStreamRequest';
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
import { uid } from './utils/ids';
import { applyToolLabelSets, toolLabel } from './utils/toolNames';
import { resolveContextLimit } from './utils/context';
import { replyElapsedMs } from './utils/duration';
import { baseNameOf, isTempWorkspace } from './utils/workspace';
import { playAuthSound, playFormSound } from './utils/notification';
import { perfMark, startPerfProbe } from './utils/perfProbe';

import type {
  ChatMessage,
  CollabUsage,
  CompactRunState,
  Conversation,
  HistoryMode,
  MobileWebStatus,
  PathInspect,
  PickedFile,
  PickedImage,
  Settings,
  TextPreview,
  ThinkingCaps,
  ThinkingLevel,
} from './types';
import { THINKING_LEVELS, normalizeThinking } from './types';
import type {
  WailsCloseConfirmEvent,
  WailsCompactProgress,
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
/* 流式瞬态(按对话的速率读数、上下文预算、停止句柄、完成标识)归 composables/useStreamRequest,
 * 见下方「流式请求」实例化。 */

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
const openPath = async (path: string, external: boolean | 'markdown' = false) => {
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
  if (external === 'markdown' && (info.isExecutable || !info.isText || /\.(?:pdf|zip|rar|7z|docx?|xlsx?|pptx?|png|jpe?g|gif|webp|mp[34]|wav|mov|dll|lnk|msix|scr)$/i.test(path))) {
    const err = await go.main.App.RevealInExplorer(path);
    if (err) toastMsg(err);
    return;
  }
  if (info.isExecutable) {
    askExeConfirm(path);
    return;
  }
  if (info.isText && external !== true) {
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
  truncateMessages,
  deleteMsg,
  patchMsg,
  accumulateUsage,
  toWailsMsg,
  toHistory,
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

function removeAsk<T extends { callId: string }>(asks: Ref<Record<string, T>>, callId: string) {
  const cid = Object.keys(asks.value).find((id) => asks.value[id].callId === callId);
  if (cid === undefined) return;
  const next = { ...asks.value };
  delete next[cid];
  asks.value = next;
}
const removeToolAskByCallId = (callId: string) => removeAsk(toolAsks, callId);
const removeFormAskByCallId = (callId: string) => {
  stopFormAutoSkip(callId);
  removeAsk(formAsks, callId);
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
/* 提示条文案(interruptHeadline / interruptDetail)随流式生命周期一起在
 * composables/useStreamRequest 内,异常与用户停止两条路径共用同一套口径。 */

/* ---------- 流式请求(生命周期见 composables/useStreamRequest) ----------
 * App 只做装配:注入会话数据、设置、队列与提示条;发起走 sendPrompt、停止走 stopConvStream。 */

/** 流式事件里的三类交互(工具授权确认 / ask_user 表单提问 / 循环检测确认):
 *  它们只动界面状态(按对话隔离)与提示音,不参与流式生命周期,留在 App 处理。 */
const onAskEvent = (ev: WailsStreamEvent, convId: string) => {
  switch (ev.kind) {
    case 'tool_ask':
      /* agent:写操作需要用户确认(Go 端阻塞等待 AnswerToolAsk)。按对话隔离存储。
       * 该对话开启「自动批准」时不弹确认条,直接回「允许一次」。 */
      if (ev.tool !== 'loop_delivery' && convAutoApprove(ev.convId || convId)) {
        window.go?.main?.App?.AnswerToolAsk(ev.callId || '', true).catch(() => undefined);
        toastMsg(`自动批准:已同意${toolLabel(ev.tool || '')}`);
        return;
      }
      if (ev.convId) {
        toolAsks.value = {
          ...toolAsks.value,
          [ev.convId]: { callId: ev.callId || '', tool: ev.tool || '', args: ev.args || '' },
        };
      }
      /* 授权请求提示音(开关开启时) */
      if (settings.value.notifySound) playAuthSound(settings.value.notifySoundStyle, settings.value.notifyVolume);
      return;
    case 'tool_form': {
      /* agent:ask_user 表单提问(Go 端阻塞等待 AnswerForm) */
      let parsed: { title?: string; questions?: FormAsk['questions'] } = {};
      try {
        parsed = JSON.parse(ev.args || '{}');
      } catch {
        /* 参数非法:直接回空,避免卡死 */
        window.go?.main?.App?.AnswerForm(ev.callId || '', '').catch(() => undefined);
        return;
      }
      if (ev.convId) {
        formAsks.value = {
          ...formAsks.value,
          [ev.convId]: { callId: ev.callId || '', title: parsed.title, questions: parsed.questions || [] },
        };
      }
      /* 问卷提问提示音(开关开启时) */
      if (settings.value.notifySound) playFormSound(settings.value.notifySoundStyle, settings.value.notifyVolume);
      /* 该对话开启「自动批准」→ 启动 5 分钟倒计时,到期自动跳过 */
      if (ev.convId && convAutoApprove(ev.convId)) startFormAutoSkip(ev.callId || '');
      return;
    }
    case 'loop_detected': {
      /* 工具调用疑似陷入循环:弹窗让用户决定继续或结束(Go 端阻塞等待 AnswerLoop)。
       * 该对话开启「自动批准」时自动选择「继续」。 */
      if (convAutoApprove(ev.convId || convId)) {
        window.go?.main?.App?.AnswerLoop(ev.requestId, true);
        toastMsg('自动批准:循环检测确认已自动继续');
        return;
      }
      const cont = window.confirm(
        '检测到工具调用可能陷入循环(相同的工具反复调用)。\n\n确定(继续) — 继续执行\n取消(结束) — 结束本次对话'
      );
      window.go?.main?.App?.AnswerLoop?.(ev.requestId, cont);
      return;
    }
  }
};

const {
  streamRate,
  tokRates,
  liveTokRates,
  ctxBudgets,
  streamingConvIds,
  doneConvIds,
  clearConvDone,
  stopConvStream,
  sendGuide,
  sendPrompt,
} = useStreamRequest({
  chat,
  setChat,
  settings,
  modelForConv,
  currentModel: () => model.value,
  patchConv,
  patchMsg,
  accumulateUsage,
  flushNow,
  toastMsg,
  patchCompactRun,
  compactRunOf: (convId) => compactRuns.value[convId],
  requestAlign,
  clearConvAsks,
  dropFormAskByCallId: removeFormAskByCallId,
  onAskEvent,
  flushQueue: (convId) => flushQueue(convId),
  keepGuides: (convId, items) => keepGuides(convId, items),
});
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
const { queuedFor, convBusy, enqueueSend, takeQueued, removeQueued, updateQueued, flushQueue, keepGuides, clearQueue } = useSendQueue({
  streamingConvIds,
  conversations: () => conversations.value,
  onNotify: (msg) => toastMsg(msg),
  onDispatch: (convId, text, images, files) => dispatchSend(convId, text, images, files),
});

const guideQueued = (queueId: string, asGuide: boolean) => {
  const convId = activeId.value;
  if (!convId) return;
  const item = takeQueued(convId, queueId);
  if (!item) return;
  if (!asGuide) {
    dispatchSend(convId, item.text, item.images, item.files);
    return;
  }
  /* 引导投给进行中的请求;该对话没有流式在跑时保留原文,需手动发送 */
  if (!sendGuide(convId, item)) keepGuides(convId, [item]);
};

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

const { regenerate, reanswer, continueReply } = useMessageReplay({
  stopConvStream, toHistory, toastMsg, sendPrompt,
  findConversation: (id) => conversations.value.find((c) => c.id === id),
  truncate: truncateMessages,
});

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
  truncateMessages(p.convId, idx + 1);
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

/** 提示词片段目录(%AppData%\Felix\prompts):设置面板展示与「打开目录」用 */
const promptDir = ref('');
const loadPromptDir = async (): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.PromptDir) return;
  promptDir.value = await go.main.App.PromptDir();
};
loadPromptDir();

useGlobalShortcuts({
  toggleSidebar: () => setSidebarCollapsed((v) => !v),
  toggleSettings: () => { settingsOpen.value = !settingsOpen.value; },
  newConv,
  shortcut: () => settings.value.settingsShortcut,
});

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
  window.addEventListener('keydown', onConfirmEsc);
  /* 整窗兜底:阻止 WebView 把拖入的文件当成导航目标(否则拖到输入区以外的地方
   * 会直接跳去打开该文件、界面变空白)。只 preventDefault,不阻断事件传播,
   * 宿主 wails:file-drop 与输入区的高亮/分流都不受影响。 */
  window.addEventListener('dragover', preventFileNav);
  window.addEventListener('drop', preventFileNav);
});
onBeforeUnmount(() => {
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
      :on-guide-queued="guideQueued"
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
