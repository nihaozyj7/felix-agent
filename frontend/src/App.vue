<script setup lang="ts">
/* App 根组件(React App.tsx 的 Vue 版,渐进迁移):
 * - 布局分支:TopBar / Sidebar / StatusBar / Toast 与会话管理
 * - 本分支(对话主流程):ChatPane 接入,sendPrompt 流式核心全部迁入
 * - 弹窗(Settings/上下文/历史)在后续功能分支接入 */
import { ref, computed, watch, onMounted, onBeforeUnmount, nextTick, defineAsyncComponent } from 'vue';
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
import { fontCss } from './utils/fonts';
import { toolLabel } from './utils/toolNames';
import { resolveContextLimit } from './utils/context';
import { cutoffStart } from './utils/contextCanvas';
import { avgSpeed, recordSpeed, recordTokenRatio, SPEED_FALLBACK, tokenRatio } from './utils/speed';
import { nextStopAfter, scanBatchStops } from './utils/sentences';
import { blocksToText } from './utils/markdown';
import { playAuthSound, playFormSound, playDoneSound, SOUND_STYLES } from './utils/notification';

/** 合法的提示音风格 key(用于旧数据兜底) */
const SOUND_STYLE_KEYS: string[] = SOUND_STYLES.map((s) => s.key);
import {
  applyStreamEvent,
  buildPlayView,
  closeStreamModel,
  emptyStreamModel,
  replayEvents,
  segmentsToFullText,
  segmentsToText,
  segmentsToThink,
} from './streamModel';
import type { ReplyStreamModel } from './streamModel';
import type {
  ChatMessage,
  Conversation,
  PathInspect,
  PickedImage,
  QueuedSend,
  ReplyStats,
  Seg,
  Settings,
  TextPreview,
  ThinkingLevel,
} from './types';
import { THINKING_LEVELS } from './types';
import type {
  WailsChatMessage,
  WailsMCPStatus,
  WailsStreamEvent,
  WailsUsage,
  WailsWorkspaceDeleteImpact,
  WailsWorkspaceOpener,
} from './wails.d';

/* 弹窗组件懒加载(首屏不下载,打开时才拉取):
 * SettingsModal/ContextManagerModal/WorkspaceHistoryModal 仅在
 * 打开时渲染,拆成独立 chunk 可显著减少首屏 JS 解析量。 */
const SettingsModal = defineAsyncComponent(() => import('./components/SettingsModal.vue'));
const ContextManagerModal = defineAsyncComponent(() => import('./components/ContextManagerModal.vue'));
const WorkspaceHistoryModal = defineAsyncComponent(() => import('./components/WorkspaceHistoryModal.vue'));

const MODEL_KEY = 'wrc-chat-model';
const SIDEBAR_KEY = 'wrc-sidebar-w';
const SIDEBAR_COLLAPSED_KEY = 'wrc-sidebar-collapsed';
/** 上次用来打开工作区的程序(资源管理器 / 某个 IDE) */
const OPEN_WORKSPACE_OPENER_KEY = 'wrc-workspace-opener';
const MIN_W = 220;
const MAX_W = 400;
/** 流式渲染速率:播放节奏实时跟随本次流式输出的到达速率(字符/秒)
 *  RATE_WINDOW_MS:实时速率滑动窗口(ms)——窗口内平均到达速率即播放速率,
 *    窗口越短响应越快、越易受网络突发影响;2s 兼顾平滑与实时。
 *  MIN_RATE_SAMPLE_MS:速率采样最小时间跨度(过短忽略,防瞬时尖峰)。
 *  MAX_STREAM_RATE:实时速率钳制上限(防止大 chunk 涌入时瞬间吐字)。
 *  MIN_BPS/MAX_BPS:每秒展示的「批」数上下限——太慢跟不上生成、太快会闪。
 *  CATCHUP_BUDGET_MS:流结束(done)后剩余批次的补完时间预算。
 *  TOKEN_RATE_WINDOW_MS:状态行「每秒平均 token 数」的统计窗口(最近 1 分钟)。 */
const RATE_WINDOW_MS = 2000;
const MIN_RATE_SAMPLE_MS = 200;
const MAX_STREAM_RATE = 1200;
const MIN_BPS = 1.5;
const MAX_BPS = 30;
const CATCHUP_BUDGET_MS = 1500;
const TOKEN_RATE_WINDOW_MS = 60000;

let seq = 0;
const uid = () => `id-${Date.now()}-${seq++}`;

function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function short(text: string, n: number): string {
  return text.length > n ? text.slice(0, n) + '…' : text;
}

/** 归一化对话思考强度:兼容旧数据(boolean:true→medium, false→off);非法值 → undefined(跟随设置默认) */
function normalizeThinking(v: unknown): ThinkingLevel | undefined {
  if (v === true) return 'medium';
  if (v === false) return 'off';
  if (v === 'off' || v === 'low' || v === 'medium' || v === 'high') return v;
  return undefined;
}

const DEFAULT_SETTINGS: Settings = {
  apiServer: 'https://api.deepseek.com/v1',
  apiKey: '',
  defaultModel: '',
  titleModel: '',
  models: [],
  visionModels: [],
  theme: 'dark',
  fontFamily: 'system',
  startMode: 'new',
  uiFontSize: 14,
  bubbleFontSize: 15,
  sendShortcut: 'enter',
  language: '中文',
  historyLimit: 0,
  settingsShortcut: { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' },
  defaultThinking: 'medium',
  temperature: 0.7,
  contextLimit: 'auto',
  compressThreshold: 70,
  permissionMode: 'auto',
  toolPermissions: {},
  disabledTools: [],
  disabledSkills: [],
  mcpServers: [],
  skillDirs: [],
  notifySound: false,
  notifySoundStyle: 'classic',
  autoContinue: true,
};

/** 兜底补全设置,防止旧数据缺字段 */
function normalizeSettings(cfg: Partial<Settings> | null | undefined): Settings {
  const base: Settings = { ...DEFAULT_SETTINGS, ...(cfg || {}) };
  if (!base.models) base.models = [];
  /* 过滤空/空白模型名:历史数据或异常写入可能残留空字符串,导致下拉框出现空白选项 */
  base.models = base.models.filter((m) => typeof m === 'string' && m.trim() !== '');
  /* 图片输入模型列表:兜底缺字段,并只保留 models 中实际存在的项 */
  if (!Array.isArray(base.visionModels)) base.visionModels = [];
  base.visionModels = base.visionModels.filter((m) => typeof m === 'string' && base.models.includes(m));
  if (base.theme !== 'light') base.theme = 'dark';
  if (!base.apiServer) base.apiServer = DEFAULT_SETTINGS.apiServer;
  if (base.defaultModel && !base.models.includes(base.defaultModel)) base.defaultModel = '';
  if (base.titleModel && !base.models.includes(base.titleModel)) base.titleModel = '';
  if (base.startMode !== 'last') base.startMode = 'new';
  if (typeof base.notifySound !== 'boolean') base.notifySound = false;
  if (!SOUND_STYLE_KEYS.includes(base.notifySoundStyle)) base.notifySoundStyle = 'classic';
  if (typeof base.autoContinue !== 'boolean') base.autoContinue = true;
  /* 外观:界面字号 12-20、气泡字号 12-24,越界回退默认 */
  if (typeof base.uiFontSize !== 'number' || base.uiFontSize < 12 || base.uiFontSize > 20) base.uiFontSize = 14;
  if (typeof base.bubbleFontSize !== 'number' || base.bubbleFontSize < 12 || base.bubbleFontSize > 24)
    base.bubbleFontSize = 15;
  /* 对话行为 */
  if (!base.language || !base.language.trim()) base.language = '中文';
  if (base.sendShortcut !== 'ctrl' && base.sendShortcut !== 'shift') base.sendShortcut = 'enter';
  if (typeof base.historyLimit !== 'number' || base.historyLimit < 0) base.historyLimit = 0;
  if (!base.settingsShortcut || !base.settingsShortcut.code) {
    base.settingsShortcut = { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' };
  }
  /* 生成参数:思考强度(兼容旧布尔值:true→medium, false→off) */
  {
    const dt = base.defaultThinking as unknown;
    if (dt === true) base.defaultThinking = 'medium';
    else if (dt === false) base.defaultThinking = 'off';
    else if (!['off', 'low', 'medium', 'high'].includes(dt as string)) base.defaultThinking = 'medium';
  }
  if (typeof base.temperature !== 'number' || base.temperature < 0 || base.temperature > 2) base.temperature = 0.7;
  /* 上下文数量:'auto' 或 ≥1024 的数字 */
  if (base.contextLimit !== 'auto' && (typeof base.contextLimit !== 'number' || base.contextLimit < 1024)) {
    base.contextLimit = 'auto';
  }
  /* 压缩阈值:0-100(%) */
  if (typeof base.compressThreshold !== 'number' || base.compressThreshold < 0 || base.compressThreshold > 100) {
    base.compressThreshold = 70;
  }
  /* agent 能力字段(对话自身即 agent,无独立 agent 定义) */
  if (base.permissionMode !== 'ask' && base.permissionMode !== 'yolo') base.permissionMode = 'auto';
  if (!base.toolPermissions) base.toolPermissions = {};
  if (!base.disabledTools) base.disabledTools = [];
  if (!base.disabledSkills) base.disabledSkills = [];
  if (!base.mcpServers) base.mcpServers = [];
  if (!base.skillDirs) base.skillDirs = [];
  return base;
}

/* ---------- 持久化状态 ---------- */
const { chat, setChat, restored: chatRestored, lastActiveId } = useChatStore();
const [model, setModel] = useLocalStorage<string>(MODEL_KEY, '');
const [sidebarW, setSidebarW] = useLocalStorage<number>(SIDEBAR_KEY, 280);
const [sidebarCollapsed, setSidebarCollapsed] = useLocalStorage<boolean>(SIDEBAR_COLLAPSED_KEY, false);

/* ---------- 设置 ---------- */
/* 初始 theme 从 wrc-theme 镜像读取(index.html 内联脚本同源),避免首帧用默认
 * dark 覆盖内联脚本已预设的浅色主题、造成二次闪烁;真实值随后由 GetConfig 回填。 */
function readInitialSettings(): Settings {
  let theme: Settings['theme'] = DEFAULT_SETTINGS.theme;
  try {
    const t = window.localStorage.getItem('wrc-theme');
    if (t === 'light' || t === 'dark') theme = t;
  } catch {
    /* ignore */
  }
  return { ...DEFAULT_SETTINGS, theme };
}
const settings = ref<Settings>(readInitialSettings());
const settingsOpen = ref(false);
const settingsLoaded = ref(false);

/* ---------- 瞬态状态 ---------- */
const toast = ref<string | null>(null);
/* 气泡路径点击:文本预览弹出层 / exe 二次确认 */
const textPreview = ref<{ title: string; content: string; truncated: boolean } | null>(null);
const exeConfirmPath = ref<string | null>(null);
/* 输入区已附加的图片(发送时随请求携带,发送后清空) */
const pickedImages = ref<PickedImage[]>([]);
const dragging = ref(false);
/* 当前流式回复的渲染播放速率(字符/秒):发送前取该模型最近 3 条回复的平均输出速度 */
const streamRate = ref(SPEED_FALLBACK);
/* 当前流式回复的实时输出速率(token/秒,最近 1 分钟窗口平均):状态行显示 */
const tokRate = ref(0);
/* 各对话进行中的流式请求停止句柄(convId → stop)。并发支持:不同对话可同时流式,
 * 互不干扰;同一对话同一时刻只保留一个(新请求会先停旧的)。非响应式,仅在停止时读取。 */
const streamStops = new Map<string, () => void>();
/* 正在接收流式的对话 id 集合(响应式;done/error/stop 时移除)。
 * 与消息的 streaming 字段(接收+播放)不同,这里只表达「接收中」,
 * 与原 streamingActive 语义一致,供停止按钮/输入区按对话切换。 */
const streamingConvIds = ref<Set<string>>(new Set());
const contextOpen = ref(false);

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
const historyOpen = ref(false);

/* 搜索悬浮层(从 TopBar 搜索按钮呼出) */
const searchOpen = ref(false);
const searchQuery = ref('');
const searchScope = ref<'current' | 'all'>('current');

const conversations = computed(() => chat.value.conversations);
const activeId = computed(() => chat.value.activeId);
const active = computed(() => conversations.value.find((c) => c.id === activeId.value) || null);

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

/** 等待用户操作的对话集合(工具授权确认 / ask_user 表单待回答),会话列表据此显示等待状态 */
const waitingConvIds = computed(() => {
  const s = new Set<string>();
  for (const cid of Object.keys(toolAsks.value)) s.add(cid);
  for (const cid of Object.keys(formAsks.value)) s.add(cid);
  return s;
});

/** 当前对话的思考强度:对话未手动设置过时,跟随设置中的「新对话默认思考强度」 */
const convThinking = computed<ThinkingLevel>(() =>
  active.value ? normalizeThinking(active.value.thinking) ?? settings.value.defaultThinking : settings.value.defaultThinking
);

/** 当前对话是否开启「自动批准」(仅当前对话生效,切换对话各自独立) */
const activeAutoApprove = computed(() => !!active.value?.autoApprove);

/** 查询指定对话的「自动批准」开关(流式事件按事件所属对话判断,可能与当前激活对话不同) */
const convAutoApprove = (convId: string): boolean =>
  !!chat.value.conversations.find((c) => c.id === convId)?.autoApprove;

/* 模型下拉选项 = 设置中的模型列表(过滤空项,避免空白选项) */
const modelOptions = computed(() => settings.value.models.filter((m) => m && m.trim()));

/* 输入框 token 预估的「当前上下文」基数:与状态栏 sb-ctx 同源 —— 取最近一次
 * 请求的实际输入 token(lastInputTokens),旧数据缺失时回退到累计输入,
 * 避免字符估算与实际 token 偏差过大。 */
const contextTokens = computed(
  () => active.value?.usage?.lastInputTokens ?? active.value?.usage?.inputTokens ?? 0
);

/* ---------- 启动时加载设置并应用 ---------- */
onMounted(() => {
  const go = window.go;
  if (go?.main?.App?.GetConfig) {
    go.main.App.GetConfig()
      .then((cfg: Partial<Settings>) => {
        const normalized = normalizeSettings(cfg);
        settings.value = normalized;
        /* 与 persistSettings 保持一致:同步主题镜像,供下次启动防闪烁 */
        try {
          window.localStorage.setItem('wrc-theme', normalized.theme);
        } catch {
          /* ignore */
        }
      })
      .catch(() => undefined)
      .finally(() => {
        settingsLoaded.value = true;
      });
  } else {
    settingsLoaded.value = true;
  }
});

/* 启动时清理上次会话残留的 running 工具段:应用在工具执行中被关闭/崩溃时,
 * 收不到流结束事件,localStorage 里会留下永远转圈的段;此处一次性标记为中断。
 * 需等 useChatStore 恢复(chatRestored)后再执行,否则恢复的数据会覆盖清理结果。 */
watch(chatRestored, (restored) => {
  if (!restored) return;
  setChat((s) => {
    let dirty = false;
    const conversations = s.conversations.map((c) => {
      const messages = c.messages.map((m) => {
        const segs = m.segments || [];
        if (!segs.some((st) => st.type === 'tool' && st.status === 'running')) return m;
        dirty = true;
        return {
          ...m,
          segments: segs.map((st) =>
            st.type === 'tool' && st.status === 'running'
              ? { ...st, status: 'interrupted' as const, error: '应用在上次执行中被关闭,工具已中断' }
              : st
          ),
        };
      });
      return { ...c, messages };
    });
    return dirty ? { ...s, conversations } : s;
  });
});

/* 启动时清理残留的流式占位消息(上次运行中断/重启后不再卡在等待回复)。
 * 同样等 chatRestored,避免恢复数据覆盖清理结果。 */
watch(chatRestored, (restored) => {
  if (!restored) return;
  setChat((s) => {
    let dirty = false;
    const conversations = s.conversations.map((c) => {
      if (!c.messages.some((m) => m.streaming)) return c;
      dirty = true;
      return { ...c, messages: c.messages.map((m) => (m.streaming ? { ...m, streaming: false } : m)) };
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

/* 模型不在可用列表时回退到默认模型;启动时为空则用默认模型/列表第一个 */
watch([settingsLoaded, model, modelOptions, () => settings.value.defaultModel], () => {
  if (!settingsLoaded.value) return;
  if (model.value && !modelOptions.value.includes(model.value)) {
    setModel(settings.value.defaultModel || '');
  } else if (!model.value) {
    const fallback = settings.value.defaultModel || (modelOptions.value.length ? modelOptions.value[0] : '');
    if (fallback) setModel(fallback);
  }
});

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

/* 历史保留:超限自动清理最旧会话(新的在前,裁掉尾部;被裁的是当前激活会话则回退到第一条) */
watch([() => settings.value.historyLimit, () => conversations.value.length], () => {
  const limit = settings.value.historyLimit;
  if (!limit || limit <= 0) return;
  setChat((s) => {
    if (s.conversations.length <= limit) return s;
    const keep = s.conversations.slice(0, limit);
    const nextActive = keep.some((c) => c.id === s.activeId) ? s.activeId : keep.length ? keep[0].id : null;
    return { conversations: keep, activeId: nextActive };
  });
});

const toastMsg = (msg: string) => {
  toast.value = msg;
};

/* ---------- 气泡路径点击打开 ----------
 * 按路径类型分流:目录→资源管理器;exe→二次确认;文本→自带预览层;其他→默认程序。 */
const openPath = async (path: string) => {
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
    exeConfirmPath.value = path;
    return;
  }
  if (info.isText) {
    const res: TextPreview = await go.main.App.ReadTextPreview(path);
    if (res.error) {
      toastMsg(res.error);
      return;
    }
    textPreview.value = {
      title: path.split(/[\\/]/).pop() || path,
      content: res.content,
      truncated: res.truncated,
    };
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

/* ---------- 设置保存(变更即持久化,静默) ---------- */
const persistSettings = (data: Settings) => {
  const normalized = normalizeSettings(data);
  settings.value = normalized;
  /* 主题镜像:index.html 内联脚本据此预设 data-theme,防启动闪烁 */
  try {
    window.localStorage.setItem('wrc-theme', normalized.theme);
  } catch {
    /* ignore */
  }
  const go = window.go;
  if (go?.main?.App?.SaveConfig) {
    go.main.App.SaveConfig(normalized).catch(() => toastMsg('设置保存失败'));
  }
};

/* ---------- 会话操作 ---------- */
const selectConv = (id: string) => setChat((s) => ({ ...s, activeId: id }));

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

/* ---------- 自动批准:AI 提问倒计时自动跳过 ----------
 * 对话开启「自动批准」时,ask_user 表单提问不再无限等待:表单出现即开始 5 分钟倒计时,
 * 到期仍未提交则自动跳过(回空,模型按「未获得回答」继续)。
 * 用户手动提交/取消、流式结束、关闭自动批准都会终止倒计时。 */
const FORM_AUTO_SKIP_MS = 5 * 60 * 1000;

/** callId → 剩余秒数(>0 时表单面板显示倒计时) */
const formCountdowns = ref<Record<string, number>>({});
/** callId → 自动跳过截止时间戳 */
const formAutoDeadlines = new Map<string, number>();
let formCountdownTimer: number | undefined;

/** 该 callId 的表单是否仍在前端等待填写 */
const isFormPending = (callId: string): boolean =>
  Object.values(formAsks.value).some((a) => a.callId === callId);

/** 停止单个表单的自动跳过倒计时(已提交/取消/超时/清理时调用) */
const stopFormAutoSkip = (callId: string) => {
  formAutoDeadlines.delete(callId);
  if (formCountdowns.value[callId] !== undefined) {
    const next = { ...formCountdowns.value };
    delete next[callId];
    formCountdowns.value = next;
  }
  if (formAutoDeadlines.size === 0 && formCountdownTimer !== undefined) {
    window.clearInterval(formCountdownTimer);
    formCountdownTimer = undefined;
  }
};

/** 停止全部倒计时(关闭自动批准时调用,恢复手动填写) */
const stopAllFormAutoSkips = () => {
  formAutoDeadlines.clear();
  formCountdowns.value = {};
  if (formCountdownTimer !== undefined) {
    window.clearInterval(formCountdownTimer);
    formCountdownTimer = undefined;
  }
};

/** 每秒推进倒计时;到期的表单仍待填写 → 自动跳过 */
const tickFormAutoSkip = () => {
  const now = Date.now();
  const next = { ...formCountdowns.value };
  for (const [callId, deadline] of Array.from(formAutoDeadlines)) {
    const left = Math.max(0, Math.ceil((deadline - now) / 1000));
    if (left <= 0) {
      formAutoDeadlines.delete(callId);
      delete next[callId];
      if (isFormPending(callId)) {
        toastMsg('自动批准:AI 提问超时,已自动跳过');
        answerForm(callId, '');
      }
    } else {
      next[callId] = left;
    }
  }
  formCountdowns.value = next;
  if (formAutoDeadlines.size === 0 && formCountdownTimer !== undefined) {
    window.clearInterval(formCountdownTimer);
    formCountdownTimer = undefined;
  }
};

/** 为某个表单开启自动跳过倒计时(自动批准开启时) */
const startFormAutoSkip = (callId: string) => {
  if (!callId) return;
  formAutoDeadlines.set(callId, Date.now() + FORM_AUTO_SKIP_MS);
  formCountdowns.value = { ...formCountdowns.value, [callId]: Math.round(FORM_AUTO_SKIP_MS / 1000) };
  if (formCountdownTimer === undefined) {
    formCountdownTimer = window.setInterval(tickFormAutoSkip, 1000);
  }
};

/* ---------- 搜索(悬浮层) ---------- */
/** 按关键词搜索消息内容:scope=current 只搜当前对话,all 搜全部对话 */
const searchHits = computed<SearchHit[]>(() => {
  const q = searchQuery.value.trim().toLowerCase();
  if (!q) return [];
  const convs = searchScope.value === 'current' ? (active.value ? [active.value] : []) : conversations.value;
  const hits: SearchHit[] = [];
  for (const c of convs) {
    for (const m of c.messages) {
      const text = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
      if (!text) continue;
      const idx = text.toLowerCase().indexOf(q);
      if (idx < 0) continue;
      const start = Math.max(0, idx - 40);
      const end = Math.min(text.length, idx + q.length + 40);
      hits.push({
        convId: c.id,
        convTitle: c.title,
        msgId: m.id,
        role: m.role,
        before: (start > 0 ? '…' : '') + text.slice(start, idx),
        match: text.slice(idx, idx + q.length),
        after: text.slice(idx + q.length, end) + (end < text.length ? '…' : ''),
      });
    }
  }
  return hits;
});

/** 消息列表实例(经 ChatPane 暴露):搜索命中跳转用 */
const chatPaneRef = ref<{ jumpToMsg?: (id: string) => void; focusComposer?: () => void } | null>(null);

/** 点击搜索结果:关闭悬浮层,切到对应对话并滚动到该消息 */
const jumpToSearchHit = (hit: SearchHit) => {
  searchOpen.value = false;
  if (hit.convId !== activeId.value) selectConv(hit.convId);
  nextTick(() => {
    chatPaneRef.value?.jumpToMsg?.(hit.msgId);
  });
};

/** 为新对话登记默认工作区文件夹(G 端创建 %AppData%\bee\workspace\<id>),回填路径 */
const ensureConvWorkspace = (convId: string) => {
  const go = window.go;
  if (!go?.main?.App?.CreateWorkspace) return;
  go.main.App.CreateWorkspace(convId)
    .then((path: string) => {
      if (path) patchConv(convId, { workspace: path });
    })
    .catch(() => undefined);
};

/** 构造一个对话对象(工作区异步登记;对话自身即 agent,无独立 agent) */
const makeConv = (id: string, extra: Partial<Conversation> = {}): Conversation => ({
  id,
  title: '新对话',
  group: '今天',
  time: nowTime(),
  summary: '开始一段新的对话',
  messages: [],
  ...extra,
});

/** 新建对话后把焦点交给输入框(等输入区渲染完成,直接可打字) */
const focusComposerAfterNew = () => nextTick(() => chatPaneRef.value?.focusComposer?.());

const newConv = () => {
  const id = uid();
  const conv = makeConv(id);
  setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
  ensureConvWorkspace(id);
  focusComposerAfterNew();
};

/** 在当前工作区新建对话:复用当前对话的工作区(同一文件夹),但创建全新空对话 */
const newConvInWorkspace = () => {
  const cur = active.value;
  const id = uid();
  const conv = makeConv(id, { workspace: cur?.workspace || '' });
  setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
  const go = window.go;
  if (cur?.id && go?.main?.App?.ReuseWorkspace) {
    /* 后端把新对话登记到当前对话的同一工作区路径(懒创建/复用) */
    go.main.App.ReuseWorkspace(id, cur.id)
      .then((path: string) => {
        if (path) patchConv(id, { workspace: path });
      })
      .catch(() => undefined);
  } else {
    /* 无当前对话(或预览模式)时退化为新建默认工作区 */
    ensureConvWorkspace(id);
  }
  toastMsg(cur?.id ? '已在当前工作区新建对话' : '已新建对话');
  focusComposerAfterNew();
};

/* 删除对话:先探测工作区影响。工作区是内置默认工作区且里面还有文件时,
 * 删除会把这些工作内容一并删掉 → 弹浮层让用户确认;否则直接删除。 */
const pendingDelete = ref<{ id: string; title: string; impact: WailsWorkspaceDeleteImpact } | null>(null);

/** 真正执行删除:立即从列表移除(磁盘清理由 Go 端在后台进行,见 dev/delete-async) */
const doDeleteConv = (id: string) => {
  /* 并发支持:删除正在流式的对话前先停掉其请求,避免后台继续执行 + 句柄泄漏 */
  stopConvStream(id);
  /* 该对话的排队消息一并丢弃(对话都没了,没有可发的去处) */
  clearQueue(id);
  setChat((s) => {
    const rest = s.conversations.filter((c) => c.id !== id);
    const nextActive = s.activeId === id ? (rest.length ? rest[0].id : null) : s.activeId;
    return { conversations: rest, activeId: nextActive };
  });
  window.go?.main?.App?.DeleteWorkspace(id).catch(() => undefined);
  toastMsg('已删除对话');
};

const deleteConv = (id: string) => {
  const conv = conversations.value.find((c) => c.id === id);
  const title = conv ? conv.title || '新对话' : '新对话';
  const inspect = window.go?.main?.App?.InspectWorkspaceForDelete;
  if (!inspect) {
    /* 浏览器预览模式:没有工作区可删,直接移除 */
    doDeleteConv(id);
    return;
  }
  inspect(id)
    .then((impact) => {
      /* 仅在「内置工作区 + 未被其它对话复用 + 有文件」时提示,避免无谓打扰 */
      if (impact?.managed && !impact.shared && impact.files > 0) {
        pendingDelete.value = { id, title, impact };
        return;
      }
      doDeleteConv(id);
    })
    .catch(() => doDeleteConv(id));
};

/** 确认删除(浮层里的「仍要删除」) */
const confirmDeleteConv = () => {
  const p = pendingDelete.value;
  pendingDelete.value = null;
  if (p) doDeleteConv(p.id);
};

const patchConv = (id: string, patch: Partial<Conversation>) => {
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) => (c.id === id ? { ...c, ...patch } : c)),
  }));
};

/** 打开文件夹:选择目录 → 创建新工作区与新对话(全新对话,不复用旧对话内容) */
const openFolder = async () => {
  const go = window.go;
  if (!go?.main?.App?.OpenWorkspaceFolder) {
    toastMsg('浏览器预览模式不支持打开文件夹');
    return;
  }
  const res = await go.main.App.OpenWorkspaceFolder();
  if (res.error) {
    if (res.error !== '已取消') toastMsg(res.error);
    return;
  }
  const conv = makeConv(res.convId, { workspace: res.path });
  setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: res.convId }));
  toastMsg('已打开文件夹,创建了新对话');
};

const clearActive = () => {
  const c = active.value;
  if (!c || c.messages.length === 0) return;
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((x) =>
      x.id === s.activeId ? withMessagesChanged(x, []) : x
    ),
  }));
  toastMsg('已清空当前对话');
};

/* ---------- 消息补丁辅助 ---------- */

/** 消息集合变化后的会话更新:compacted 覆盖条数口径失效需清空;
 *  发送起点(cutoffMsgId)指向的消息若已不在,一并清除,避免残留无效 id */
const withMessagesChanged = (c: Conversation, messages: ChatMessage[]): Conversation => {
  const keepCutoff = Boolean(c.cutoffMsgId && messages.some((m) => m.id === c.cutoffMsgId));
  return { ...c, messages, compacted: undefined, ...(keepCutoff ? {} : { cutoffMsgId: undefined }) };
};

const patchMsg = (convId: string, msgId: string, patch: Partial<ChatMessage>) => {
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId
        ? { ...c, messages: c.messages.map((m) => (m.id === msgId ? { ...m, ...patch } : m)) }
        : c
    ),
  }));
};

const removeMsg = (convId: string, msgId: string) => {
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId ? withMessagesChanged(c, c.messages.filter((m) => m.id !== msgId)) : c
    ),
  }));
};

/** 会话级累计用量累加(每次请求结束;基于最新 state 计算,避免闭包陈旧) */
const accumulateUsage = (convId: string, u: WailsUsage) => {
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id !== convId
        ? c
        : {
            ...c,
            usage: {
              inputTokens: (c.usage?.inputTokens || 0) + (u.promptTokens || 0),
              lastInputTokens: u.promptTokens || 0,
              cacheHitTokens: (c.usage?.cacheHitTokens || 0) + (u.cacheHitTokens || 0),
              outputTokens: (c.usage?.outputTokens || 0) + (u.completionTokens || 0),
              thinkingTokens: (c.usage?.thinkingTokens || 0) + (u.reasoningTokens || 0),
            },
          }
    ),
  }));
};

/** 消息转模型对话记录(段模型优先:只取正文 text 段,思考/工具不发给模型) */
const toWailsMsg = (m: ChatMessage): WailsChatMessage => ({
  role: (m.role === 'user' ? 'user' : 'assistant') as 'user' | 'assistant',
  content:
    m.role === 'user'
      ? m.text || ''
      : segmentsToText(m.segments) || blocksToText(m.blocks || []) || m.text || '',
});

/** 构建发送给模型的上下文:cutoffMsgId 为画布发送起点(更早的回合被用户移出
 *  上下文,与 utils/contextCanvas 口径一致);再只取未被排除(inContext !== false)
 *  且非空的消息。
 *  空消息(如被中断的流式占位)与 Go 端 buildAgentMessages 的跳过逻辑保持一致,
 *  否则 compacted.count 的「过滤后条数」口径会错位。 */
const toHistory = (msgs: ChatMessage[], cutoffMsgId?: string): WailsChatMessage[] =>
  msgs
    .slice(cutoffStart(msgs, cutoffMsgId))
    .filter(
      (m) => m.inContext !== false && Boolean(segmentsToText(m.segments) || m.text || (m.blocks && m.blocks.length))
    )
    .map(toWailsMsg);

/** 上下文画布「发送预览」:与发送时同源的 history 构建结果(不含系统提示/记忆注入) */
const previewHistory = computed(() => toHistory(active.value?.messages || [], active.value?.cutoffMsgId));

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
  }
) => {
  const { appendUser, history, isFirst, compacted, images } = opts;
  /* A1 摘要覆盖条数的累计值:一轮请求可能触发多次压缩(每轮工具循环前检查),事件回写必须基于累计值 */
  let compactedCount = compacted?.count || 0;
  const go = window.go;
  if (!go?.main?.App?.StartStream) {
    toastMsg('当前为浏览器预览模式,请运行 wails dev 使用真实模型');
    return;
  }
  /* 当前对话的思考强度:对话未手动设置过时跟随「新对话默认思考强度」 */
  const convTh = normalizeThinking(conversations.value.find((c) => c.id === convId)?.thinking);
  const thinking = convTh ?? settings.value.defaultThinking;

  if (appendUser) {
    const userMsg: ChatMessage = { id: uid(), role: 'user', time: nowTime(), text: prompt };
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? {
              ...c,
              messages: [...c.messages, userMsg],
              title: short(prompt, 16),
              summary: short(prompt, 18),
            }
          : c
      ),
    }));
  }

  /* 占位 AI 消息(流式回填) */
  const aiMsgId = uid();
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId
        ? {
            ...c,
            messages: [
              ...c.messages,
              { id: aiMsgId, role: 'ai', time: nowTime(), text: '', think: '', streaming: true, startedAt: Date.now() } as ChatMessage,
            ],
          }
        : c
    ),
  }));

  /* 显式告知消息列表:把这条 AI 气泡对齐到视口顶部(回复自上而下生长) */
  requestAlign(aiMsgId);

  const requestId = uid();
  /* 渲染播放速率:初始取该模型最近 3 条回复的平均输出速度(字符/秒),仅作
   * 首个实时样本到达前的兜底;流开始后由 liveRate 实时测量接管。 */
  const playRate = avgSpeed(model.value);
  streamRate.value = playRate;
  /* 记录本次请求使用的模型:播放期间(可能跨几十秒)切换模型时,
   * 速度样本仍记到发起请求的模型上 */
  const reqModel = model.value;

  /* ---- 实时速率测量:分批节奏跟随本次流式输出的真实到达速率 ----
   * 数据到达速率 ≈ 模型真实生成速度(经网络传输)。按 RATE_WINDOW_MS 滑动窗口
   * 统计**正文(text)**增量的到达速率,playTick 据此换算「每秒展示多少批」——
   * 显示与生成基本同步,不再被历史平均速率拖慢(历史平均可能远低于本次)。
   * 只统计正文:思考段不参与播放,若把它的字符也算进来(通常占 90% 以上),
   * 会把这个速率抬得远高于正文真实输出速度,正文就会一坨一坨地蹦出来。 */
  let liveRate = playRate;
  let rateChars = 0; // 已计入播放速率采样的正文字符总数
  let ratePoints: Array<{ t: number; chars: number }> = [];

  /* ---- 实时 token 速率(状态行「tok/s」) ----
   * 真实 usage 只在回复结束时返回,流式中用「每模型 token/字符 比」把到达字符数换算
   * 为估算 token,再按 TOKEN_RATE_WINDOW_MS 滑动窗口算「最近一分钟平均每秒 token 数」。
   * 计时器每秒重算一次,使窗口内老样本过期后数值自然回落。 */
  const tokRatio = tokenRatio(reqModel);
  let tokChars = 0;
  let tokPoints: Array<{ t: number; tok: number }> = [];
  const recomputeTokRate = () => {
    if (tokPoints.length < 2) return;
    const a = tokPoints[0];
    const b = tokPoints[tokPoints.length - 1];
    const dt = (b.t - a.t) / 1000;
    if (dt >= 1) tokRate.value = (b.tok - a.tok) / dt;
  };
  let tokTimer = window.setInterval(recomputeTokRate, 1000);
  const stopTokTimer = () => {
    if (tokTimer) {
      window.clearInterval(tokTimer);
      tokTimer = 0;
    }
  };
  tokRate.value = 0;

  const onRateSample = (deltaLen: number, isText: boolean) => {
    if (deltaLen <= 0) return;
    const now = performance.now();
    /* token 估算采样(think+text 都算,窗口为最近一分钟) */
    tokChars += deltaLen;
    tokPoints.push({ t: now, tok: tokChars * tokRatio });
    const tokCutoff = now - TOKEN_RATE_WINDOW_MS;
    while (tokPoints.length > 1 && tokPoints[0].t < tokCutoff) tokPoints.shift();
    /* 播放节奏只用正文增量估算 */
    if (!isText) return;
    rateChars += deltaLen;
    ratePoints.push({ t: now, chars: rateChars });
    const cutoff = now - RATE_WINDOW_MS;
    while (ratePoints.length > 1 && ratePoints[0].t < cutoff) ratePoints.shift();
    if (ratePoints.length >= 2) {
      const first = ratePoints[0];
      const last = ratePoints[ratePoints.length - 1];
      const dt = (last.t - first.t) / 1000;
      if (dt >= MIN_RATE_SAMPLE_MS / 1000) {
        const r = (last.chars - first.chars) / dt;
        if (r >= 1) liveRate = Math.min(r, MAX_STREAM_RATE);
      }
    }
  };
  /* 数据层:段模型由事件驱动累积(append-only,多块收多快,不阻塞界面);
   * eventLog 保留全部事件,乱序到达(seq 倒退)时按 seq 排序全量重放,自愈重建。 */
  let smodel: ReplyStreamModel = emptyStreamModel();
  let eventLog: WailsStreamEvent[] = [];
  let lastSeq = 0; // 已处理的最大事件序号
  let finished = false; // 已结束(不再接收新事件)

  /* ---- 分批播放(严格段序,句/短句为一批) ----
   * 数据层(smodel.segments)保持纯净;播放进度是渲染层视图 view:按「批」推进而不是
   * 逐字——段内文本按句子/短句切分(见 utils/sentences),一次揭示一整批,批内不出现
   * 半句;节奏跟随本次流式输出的真实到达速率。思考段播完才轮到下一段。 */
  const playCursor = new Map<string, number>(); // segId -> 已显示字符数(总是落在批边界上)
  const playScans = new Map<string, { scanned: number; stops: number[] }>(); // segId -> 分批扫描状态
  let playRaf = 0;
  let lastReveal = 0; // 上一批揭示的时间戳(节奏控制)
  let playCompleted = false; // 播放已结束(收尾或打断)
  /* done 事件的收尾数据(播放完/打断时统一使用) */
  let lastUsage: WailsUsage | undefined;
  let lastFirstMs = 0;
  let lastTotalMs = 0;

  /* 构建播放视图(纯函数,见 streamModel.buildPlayView):text 段截断到已播
   * 字符(未轮到不显示),播放中段 open=true,播完闭合;工具段按段序排队。
   * 思考段原样透传、不参与排队(气泡不渲染它,让它排队只会把正文挡住)。 */
  const buildPlayViewLocal = () => buildPlayView(smodel.segments, playCursor);
  /* 待播内容只算正文段:思考段的播放进度与界面无关 */
  const hasPending = (): boolean =>
    smodel.segments.some(
      (s) => s.type === 'text' && (playCursor.get(s.id) ?? 0) < s.text.length
    );

  /** 取某段的分批边界;段已闭合(不再增长)时把末尾残余一并作为最后一批 */
  const stopsFor = (seg: Extract<Seg, { type: 'think' | 'text' }>): number[] => {
    let st = playScans.get(seg.id);
    if (!st) {
      st = { scanned: 0, stops: [] };
      playScans.set(seg.id, st);
    }
    st.scanned = scanBatchStops(seg.text, st.scanned, st.stops);
    const tail = st.stops.length > 0 ? st.stops[st.stops.length - 1] : 0;
    if (!seg.open && tail < seg.text.length) return [...st.stops, seg.text.length];
    return st.stops;
  };

  /** 下一批的间隔(ms):跟随实时生成速率换算为「批/秒」;done 后在预算内补完剩余批次 */
  const batchIntervalMs = (stops: number[]): number => {
    const k = stops.length;
    const from = Math.max(0, k - 9);
    const gap = k >= 2 ? (stops[k - 1] - stops[from]) / (k - 1 - from) : 24;
    const bps = Math.min(MAX_BPS, Math.max(MIN_BPS, liveRate / Math.max(gap, 8)));
    let interval = 1000 / bps;
    if (finished) {
      let chars = 0;
      for (const s of smodel.segments) {
        if (s.type === 'text') {
          chars += Math.max(0, s.text.length - (playCursor.get(s.id) ?? 0));
        }
      }
      const remain = Math.max(1, Math.ceil(chars / Math.max(gap, 8)));
      interval = Math.min(interval, Math.max(16, CATCHUP_BUDGET_MS / remain));
    }
    return interval;
  };

  /* ---- 渲染合批:每帧最多 patchMsg 一次 ----
   * 原实现:每个段事件(applyEvent)与每一播放帧(playTick)各自 patchMsg,高速输出
   * 时一帧内可能 patch 多次(事件到达 + 播放推进叠加),每次都重建 conversations
   * 数组并触发整个消息列表 diff。合批后统一走 rAF,一帧只刷一次界面。
   * streaming 用 !playCompleted:接收中与 done 后收尾播放期间都保持 true,
   * 只在 onPlayComplete / fastFinish(直接 patch)时落 false。 */
  let renderRaf = 0;
  let renderDirty = false;
  const scheduleRender = () => {
    if (renderDirty) return;
    renderDirty = true;
    renderRaf = requestAnimationFrame(() => {
      renderRaf = 0;
      renderDirty = false;
      patchMsg(convId, aiMsgId, {
        segments: smodel.segments,
        view: buildPlayViewLocal(),
        streaming: !playCompleted,
      });
    });
  };
  const cancelRender = () => {
    if (renderRaf) {
      cancelAnimationFrame(renderRaf);
      renderRaf = 0;
    }
    renderDirty = false;
  };

  /* 播放完成(仅 done 后调用):最终收尾——全量闭合视图、落 text/think/stats、
   * 记录速度样本、标题生成与 git 提交 */
  const onPlayComplete = () => {
    if (playCompleted || !finished) return;
    playCompleted = true;
    streamStops.delete(convId);
    cancelRender();
    const closed = closeStreamModel(smodel);
    const stats: ReplyStats | undefined = lastUsage
      ? {
          promptTokens: lastUsage.promptTokens,
          completionTokens: lastUsage.completionTokens,
          cacheHitTokens: lastUsage.cacheHitTokens,
          cacheMissTokens: lastUsage.cacheMissTokens,
          thinkingTokens: lastUsage.reasoningTokens || 0,
          firstMs: lastFirstMs,
          totalMs: lastTotalMs,
        }
      : undefined;
    patchMsg(convId, aiMsgId, {
      segments: closed.segments,
      view: undefined,
      /* 冗余落 text/think:复制按钮与旧数据/持久化兼容 */
      text: segmentsToFullText(closed.segments),
      think: segmentsToThink(closed.segments),
      streaming: false,
      ...(stats ? { stats } : {}),
    });
    /* 记录本次回复输出速度(字符/秒):供下一次该模型的气泡渲染播放速率 */
    if (lastTotalMs > 0) {
      recordSpeed(
        reqModel,
        segmentsToFullText(closed.segments).length + segmentsToThink(closed.segments).length,
        lastTotalMs
      );
    }
    /* 收尾:停止 token 速率采样,用真实 usage 校准「token/字符 比」并把状态行
     * 的 tok/s 定格为本次回复的整体输出速率 */
    stopTokTimer();
    if (lastUsage && lastTotalMs > 0 && lastUsage.completionTokens > 0) {
      const outChars =
        segmentsToFullText(closed.segments).length + segmentsToThink(closed.segments).length;
      if (outChars > 0) recordTokenRatio(reqModel, lastUsage.completionTokens, outChars);
      tokRate.value = lastUsage.completionTokens / (lastTotalMs / 1000);
    }
    finishDone(); /* 标题生成 + git 提交 */
    /* 本轮「全部结束」(接收完 + 播放完):若用户在此期间的发送已排队,自动发出队首 */
    flushQueue(convId);
  };

  /* 播放一帧:按「批」推进(段内按句子/短句切分),批内整体出现,不再逐字。
   * 只推正文段——思考段不参与播放(见 buildPlayView 注释)。 */
  const playTick = (ts: number) => {
    playRaf = 0;
    let pending: Extract<Seg, { type: 'text' }> | null = null;
    for (const s of smodel.segments) {
      if (s.type !== 'text') continue;
      if ((playCursor.get(s.id) ?? 0) < s.text.length) {
        pending = s;
        break;
      }
    }
    if (!pending) {
      onPlayComplete();
      return;
    }
    const stops = stopsFor(pending);
    const cur = playCursor.get(pending.id) ?? 0;
    const next = nextStopAfter(stops, cur);
    /* 到点才揭示下一批;当前段尚无完整句可显时保持等待(新内容到达后自然推进) */
    if (next !== undefined && ts - lastReveal >= batchIntervalMs(stops)) {
      playCursor.set(pending.id, next);
      lastReveal = ts;
      scheduleRender();
    }
    if (hasPending()) {
      playRaf = requestAnimationFrame(playTick);
    } else {
      onPlayComplete();
    }
  };

  /* 启动播放:有未播完段则开始逐字播放;否则(done 已到且内容已播完)直接收尾 */
  const ensurePlay = () => {
    if (playCompleted) return;
    if (hasPending()) {
      if (!playRaf) {
        lastReveal = 0;
        playRaf = requestAnimationFrame(playTick);
      }
    } else if (finished) {
      onPlayComplete();
    }
  };

  /* 立即收尾(停止/异常):剩余内容瞬间全显,不再逐字播放。
   * 与 onPlayComplete 一致地冗余落 text/think(编辑/复制/持久化兼容)。 */
  const fastFinish = () => {
    playCompleted = true;
    streamStops.delete(convId);
    stopTokTimer();
    cancelRender();
    if (playRaf) {
      cancelAnimationFrame(playRaf);
      playRaf = 0;
    }
    const closed = closeStreamModel(smodel);
    patchMsg(convId, aiMsgId, {
      segments: closed.segments,
      view: undefined,
      text: segmentsToFullText(closed.segments),
      think: segmentsToThink(closed.segments),
      streaming: false,
    });
  };

  /* 应用一个段事件到模型并同步界面(数据到多少收多少,不阻塞) */
  const applyEvent = (ev: WailsStreamEvent) => {
    const seq = ev.seq ?? 0;
    eventLog.push(ev);
    if (seq > 0 && seq < lastSeq) {
      // 乱序到达:按 seq 排序全量重放,保证段序列正确
      smodel = replayEvents(eventLog);
    } else {
      lastSeq = seq;
      smodel = applyStreamEvent(smodel, ev);
    }
    /* 渲染视图由播放器推进;这里同步 view:若前面的文本段已播完(hasPending 为空),
     * 播放器不会启动,工具段/新内容需随数据到达立即显示,不能等 done 才出现。
     * 合批:只标记「需要刷新」,由 scheduleRender 每帧最多 patchMsg 一次。 */
    scheduleRender();
    ensurePlay();
  };

  /* 流式结束收尾:标题生成(首条消息)与自动 git 提交(对话快照 + 工作区改动) */
  const finishDone = () => {
    /* 用量已在每轮 usage 事件实时累加,此处不再累加(done 的 usage 为全部轮次
     * 累计,重复累加会 double-count);仅把 stats 附到消息上。 */

    /* 首条消息 → 用标题模型生成标题与摘要 */
    if (isFirst && settings.value.titleModel) {
      go.main.App.GenerateMeta(prompt)
        .then((res) => {
          if (!res.error && (res.title || res.summary)) {
            patchConv(convId, {
              ...(res.title ? { title: res.title } : {}),
              ...(res.summary ? { summary: res.summary } : {}),
            });
          }
        })
        .catch(() => undefined);
    }

    /* 对话完成 → 自动 git 提交(对话快照 + 工作区文件改动)。
     * 延后一拍读取最新 conversations(含刚回填的回复)。 */
    if (go.main.App.CommitWorkspace) {
      window.setTimeout(() => {
        const convNow = chat.value.conversations.find((c) => c.id === convId);
        if (!convNow) return;
        go.main.App.CommitWorkspace(convId, convNow.title, convNow.summary, convNow.messages)
          .then((res) => {
            /* 把本次提交(无改动时是当前 HEAD)记到这条回复上:
             * 气泡「回退到此回复」据此把工作区代码回到这条回复产生时的状态 */
            if (res.hash) patchMsg(convId, aiMsgId, { headCommit: res.hash });
            if (res.committed) toastMsg(`已提交版本 ${res.hash.slice(0, 7)}`);
          })
          .catch(() => undefined);
      }, 120);
    }
  };

  const unsub = window.runtime?.EventsOn('chat:stream', (ev: WailsStreamEvent) => {
    if (finished || ev.requestId !== requestId) return;
    /* 实时速率采样:增量按实际到达统计(不放在 applyEvent 内,
     * 避免乱序重放时对同一 delta 重复计数);播放节奏只跟正文增量走 */
    if ((ev.kind === 'think_delta' || ev.kind === 'text_delta') && ev.delta) {
      onRateSample(ev.delta.length, ev.kind === 'text_delta');
    }
    switch (ev.kind) {
      case 'think_begin':
      case 'think_delta':
      case 'think_end':
      case 'text_begin':
      case 'text_delta':
      case 'text_end':
      case 'tool_begin':
      case 'tool_result':
        /* 段事件:更新段模型并同步界面(顺序由段序列保证,数据多快界面多快) */
        applyEvent(ev);
        break;
      case 'usage':
        /* 每轮工具调用结束,模型返回具体用量 → 实时累加会话统计。
         * 状态栏的上下文占用(lastInputTokens)与总 token 数随之即时刷新,
         * 不必等整个 agent 循环结束。 */
        if (ev.usage) accumulateUsage(convId, ev.usage);
        break;
      case 'done': {
        finished = true; // 停止接收新事件
        unsub?.();
        /* 停止句柄保留到播放结束(onPlayComplete/fastFinish 才移除):
         * done 后气泡还在逐字播放,此时用户「立即发送」排队消息或点停止,
         * 仍需能把这条消息瞬间收尾,否则它会永远停在 streaming 态。 */
        markConvStreaming(convId, false);
        /* done 事件闭合所有打开的段;数据已全,剩余内容由播放器逐字播完
         * (严格段序不跳过);播放完成回调 onPlayComplete 统一收尾。
         * 注意:不能走 applyEvent(它会 patch streaming:false 造成一帧全显闪烁),
         * 这里直接更新模型,streaming 由播放器保持 true 直到播完。 */
        eventLog.push(ev);
        smodel = applyStreamEvent(smodel, ev);
        lastUsage = ev.usage;
        lastFirstMs = ev.firstMs ?? 0;
        lastTotalMs = ev.totalMs ?? 0;
        /* 流结束收尾:剩余批次由 batchIntervalMs(finished=true) 在 CATCHUP_BUDGET_MS
         * 预算内补完,既不会瞬间全量跳变,也不会无限拖。 */
        ensurePlay();
        /* 任务完成提示音(开关开启时) */
        if (settings.value.notifySound) playDoneSound(settings.value.notifySoundStyle);
        break;
      }
      case 'error': {
        finished = true;
        unsub?.();
        streamStops.delete(convId);
        markConvStreaming(convId, false);
        clearConvAsks(convId);
        /* error 事件入模型(done:true),再把 running 工具段标记为中断;
         * 异常结束 → 已生成内容瞬间全显(fastFinish),不再逐字播放。
         * 不走 applyEvent:避免 patch 与播放器竞争。 */
        eventLog.push(ev);
        smodel = applyStreamEvent(smodel, ev);
        fastFinish();
        toastMsg(ev.error || '模型调用失败');
        /* 异常也算本轮结束:排队消息继续发(避免用户排队的消息永远卡住) */
        flushQueue(convId);
        break;
      }
      case 'tool_ask':
        /* agent:写操作需要用户确认(Go 端阻塞等待 AnswerToolAsk)。按对话隔离存储。
         * 该对话开启「自动批准」时不弹确认条,直接回「允许一次」。 */
        if (convAutoApprove(ev.convId || convId)) {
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
        if (settings.value.notifySound) playAuthSound(settings.value.notifySoundStyle);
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
          if (settings.value.notifySound) playFormSound(settings.value.notifySoundStyle);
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
      case 'auto_continue':
        /* agent:检测到回复疑似被中断,已自动续跑 */
        toastMsg(ev.content || '检测到回复被中断,已自动继续');
        break;
      case 'model_retry':
        /* agent:模型调用失败(网络波动等),正在自动重试 */
        toastMsg(ev.content || '模型调用失败,正在重试');
        break;
      case 'context_compacted':
        /* 上下文已自动压缩:轻提示;若携带摘要与覆盖条数,回写会话状态,
         * 下次请求直接复用摘要,避免每轮重复压缩同样的旧内容(A1) */
        toastMsg(ev.content || '上下文已自动压缩');
        if (ev.summary && typeof ev.coveredCount === 'number' && ev.coveredCount > 0) {
          compactedCount += ev.coveredCount;
          patchConv(convId, {
            compacted: { summary: ev.summary, count: compactedCount },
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
    if (playCompleted) return; // 已收尾过,无需重复
    if (!finished) {
      finished = true;
      unsub?.();
      clearConvAsks(convId);
      go.main.App.StopStream(requestId);
      markConvStreaming(convId, false);
    }
    /* 用户主动停止 → 已生成内容瞬间全显,不再逐字播放 */
    fastFinish();
  };
  streamStops.set(convId, doStop);
  markConvStreaming(convId, true);

  /* 上下文预算:按当前模型解析窗口上限(auto 按模型表、数字为自定义),随请求传给
   * Go 端做预算检查与摘要压缩触发(0 由 Go 端兜底默认) */
  const maxContextTokens = resolveContextLimit(model.value, settings.value.contextLimit);
  go.main.App.StartStream({
    prompt,
    history,
    model: model.value,
    convId,
    requestId,
    thinking,
    maxContextTokens,
    compactedSummary: compacted?.summary || '',
    compactedCount,
    images: (images || []).map((p) => ({ path: p.path, name: p.name })),
  });
};

/* ---------- 排队发送 ----------
 * AI 正在回复(接收中或正在渲染播放)时用户再次发送,不再打断本轮,而是入队;
 * 本轮「全部结束」(done 到达且播放完成 / 出错收尾)后自动发出队首。
 * 排队项可「立即发送」(打断当前轮、马上发出这一条)或从队列移除。
 * 队列按对话隔离、仅存内存(应用重启不保留)。 */
const msgQueues = ref<Record<string, QueuedSend[]>>({});

/** 指定对话的排队消息(空数组表示没有排队) */
const queuedFor = (convId: string): QueuedSend[] => msgQueues.value[convId] ?? [];

/** 该对话是否正忙:接收中,或已 done 但气泡还在渲染播放(streaming 仍为 true) */
const convBusy = (convId: string): boolean => {
  if (streamingConvIds.value.has(convId)) return true;
  const c = conversations.value.find((x) => x.id === convId);
  return !!c?.messages.some((m) => m.streaming);
};

const setQueue = (convId: string, list: QueuedSend[]) => {
  if (list.length === 0) {
    /* 清空时删掉 key,避免空数组堆积(queuedFor 兜底返回空数组) */
    const next = { ...msgQueues.value };
    delete next[convId];
    msgQueues.value = next;
    return;
  }
  msgQueues.value = { ...msgQueues.value, [convId]: list };
};

/** 入队(返回排在第几位,从 1 开始供提示语使用) */
const enqueueSend = (convId: string, text: string, images: PickedImage[]): number => {
  const list = [...queuedFor(convId), { id: uid(), text, images }];
  setQueue(convId, list);
  return list.length;
};

/** 从队列取出指定项(取不到返回 null) */
const takeQueued = (convId: string, queueId: string): QueuedSend | null => {
  const list = queuedFor(convId);
  const item = list.find((q) => q.id === queueId);
  if (!item) return null;
  setQueue(convId, list.filter((q) => q.id !== queueId));
  return item;
};

/** 移除一条排队消息(用户放弃发送) */
const removeQueued = (convId: string, queueId: string) => {
  if (takeQueued(convId, queueId)) toastMsg('已移出排队');
};

/** 本轮结束后自动发送队首(对话仍在忙或队列为空则什么都不做) */
const flushQueue = (convId: string) => {
  if (convBusy(convId)) return;
  const head = queuedFor(convId)[0];
  if (!head) return;
  takeQueued(convId, head.id);
  const rest = queuedFor(convId).length;
  dispatchSend(convId, head.text, head.images);
  if (rest > 0) toastMsg(`已发送排队消息,还有 ${rest} 条待发送`);
};

/** 立即发送某条排队消息:当前轮还在跑就先打断它(已生成内容保留),然后马上发出这条 */
const sendQueuedNow = (convId: string, queueId: string) => {
  const item = takeQueued(convId, queueId);
  if (!item) return;
  if (convBusy(convId)) stopConvStream(convId);
  dispatchSend(convId, item.text, item.images);
};

/** 删除对话时一并丢弃它的排队消息 */
const clearQueue = (convId: string) => setQueue(convId, []);

/* ---------- 发送消息:确定目标会话后走 dispatchSend ---------- */
/** 真正发起一轮请求(不做排队判定;队列出队也走这里) */
const dispatchSend = (convId: string, text: string, images: PickedImage[]) => {
  /* 同对话若还有残留流式(例如「立即发送」已先打断),确保其收尾;
   * 跨对话互不影响——其它对话的流式继续在后台执行。 */
  stopConvStream(convId);

  const prev = conversations.value.find((c) => c.id === convId);
  /* A1:早期对话已被压缩为摘要时直接复用——前端全量传历史 + compactedCount,
   * 截断只由后端 buildAgentMessages 做一次,避免双重截断丢历史 */
  const history = toHistory(prev?.messages || [], prev?.cutoffMsgId);
  const compacted =
    prev?.compacted && prev.compacted.summary
      ? { summary: prev.compacted.summary, count: Math.min(prev.compacted.count, history.length) }
      : undefined;
  sendPrompt(convId, text, { appendUser: true, history, isFirst: !prev || prev.messages.length === 0, compacted, images });
};

/** 用户发送入口:对话正忙则排队,否则立即发送 */
const sendMessage = (raw: string) => {
  const text = raw.trim();
  if (!text) return;

  let convId = activeId.value;
  if (!convId || !conversations.value.some((c) => c.id === convId)) {
    const id = uid();
    const conv = makeConv(id);
    convId = id;
    setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
  }

  /* 附件随消息一起入队/发送,输入区立即清空 */
  const images = pickedImages.value;
  pickedImages.value = [];

  if (convBusy(convId)) {
    const pos = enqueueSend(convId, text, images);
    toastMsg(`已加入排队(第 ${pos} 条),本轮回复结束后自动发送`);
    return;
  }
  dispatchSend(convId, text, images);
};

/* ---------- 消息操作 ---------- */

/** AI 消息:重新生成(删除该回复及其后,用其前一条用户消息重新请求) */
const regenerate = (convId: string, aiMsgId: string) => {
  stopConvStream(convId);
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === aiMsgId);
  if (idx < 0) return;
  let prompt = '';
  for (let i = idx - 1; i >= 0; i--) {
    if (conv.messages[i].role === 'user') {
      prompt = conv.messages[i].text || '';
      break;
    }
  }
  if (!prompt) return;
  const history = toHistory(conv.messages.slice(0, idx), conv.cutoffMsgId);
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId ? withMessagesChanged(c, c.messages.slice(0, idx)) : c
    ),
  }));
  sendPrompt(convId, prompt, { appendUser: false, history, isFirst: false });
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
  const history = toHistory(conv.messages.slice(0, idx + 1), conv.cutoffMsgId);
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === convId ? withMessagesChanged(c, c.messages.slice(0, idx + 1)) : c
    ),
  }));
  sendPrompt(convId, prompt, { appendUser: false, history, isFirst: false });
};

/** 分叉到新对话:复制该消息(含)之前的内容到新会话并激活 */
const forkFrom = (convId: string, aiMsgId: string) => {
  const conv = conversations.value.find((c) => c.id === convId);
  if (!conv) return;
  const idx = conv.messages.findIndex((m) => m.id === aiMsgId);
  const base = idx >= 0 ? conv.messages.slice(0, idx + 1) : conv.messages.slice();
  const id = uid();
  const newConv = makeConv(id, {
    title: conv.title,
    summary: conv.summary,
    messages: base.map((m) => ({ ...m })),
  });
  setChat((s) => ({ conversations: [newConv, ...s.conversations], activeId: id }));
  ensureConvWorkspace(id);
  toastMsg('已分叉到新对话');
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
  if (head && window.go?.main?.App?.RevertWorkspaceCode) {
    try {
      const res = await window.go.main.App.RevertWorkspaceCode(p.convId, head);
      codeOk = res.ok;
      if (!res.ok && res.error) toastMsg(`代码未回退:${res.error}`);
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
  toastMsg(codeOk ? '已回退到此回复(对话 + 工作区代码)' : '已回退对话到此回复(该回复没有对应的代码版本)');
};

/** 版本回退:恢复该提交的对话消息(标题/摘要/消息) */
const handleReverted = (snapshot: { title: string; summary: string; messages: unknown }) => {
  let msgs: ChatMessage[] = [];
  try {
    if (Array.isArray(snapshot.messages)) msgs = snapshot.messages as ChatMessage[];
  } catch {
    msgs = [];
  }
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) =>
      c.id === activeId.value
        ? {
            ...withMessagesChanged(c, msgs),
            ...(snapshot.title ? { title: snapshot.title } : {}),
            ...(snapshot.summary ? { summary: snapshot.summary } : {}),
          }
        : c
    ),
  }));
  toastMsg('已回退工作区与对话到该版本');
};

/** 编辑消息文本(段模型:重建为单一正文段,保留其他字段) */
const editMsgText = (convId: string, msgId: string, text: string) => {
  patchMsg(convId, msgId, {
    text,
    blocks: undefined,
    segments: [{ type: 'text', id: 'text-edited', text, open: false }],
  });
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

/* ---------- 上下文管理(发送起点) ---------- */

/** 设置发送起点:该回合及其后进入后续请求,更早的回合被移出上下文。
 *  起点变化会改变 compacted.count 的口径,故一并清除摘要(下一轮重新压缩)。 */
const setCutoff = (convId: string, msgId: string) => {
  patchConv(convId, { cutoffMsgId: msgId, compacted: undefined });
};

/** 取消发送起点(恢复全部发送) */
const clearCutoff = (convId: string) => {
  patchConv(convId, { cutoffMsgId: undefined, compacted: undefined });
};

/* ---------- 模型 / 思考 ---------- */
const changeModel = (name: string) => {
  setModel(name);
  toastMsg(`已切换到 ${name || '默认模型'}`);
};

const changeThinking = (level: ThinkingLevel) => {
  /* 只对当前对话生效:写入对话自身的思考强度,不影响其他对话与「新对话默认」。
   * 启动默认新会话尚未真正创建(activeId=null)时,先创建会话再写入,
   * 保证新会话的思考强度下拉框可正常切换。 */
  let convId = activeId.value;
  if (!convId || !conversations.value.some((c) => c.id === convId)) {
    const id = uid();
    convId = id;
    setChat((s) => ({ conversations: [makeConv(id), ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
  }
  patchConv(convId, { thinking: level });
  const label = THINKING_LEVELS.find((o) => o.value === level)?.label || level;
  toastMsg(`该对话思考强度已设为:${label}`);
};

/* ---------- 自动批准(仅当前对话) ---------- */
/** 切换当前对话的「自动批准」开关:勾选后自动同意所有审批项(工具授权自动允许、
 *  循环检测自动继续),AI 提问则进入 5 分钟倒计时后自动跳过。
 *  与思考强度一致:仅写入当前对话,不影响其他对话;未真正创建会话时先创建。 */
const changeAutoApprove = (on: boolean) => {
  let convId = activeId.value;
  if (!convId || !conversations.value.some((c) => c.id === convId)) {
    const id = uid();
    convId = id;
    setChat((s) => ({ conversations: [makeConv(id), ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
  }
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
const cancelForm = (callId: string) => {
  removeFormAskByCallId(callId);
  window.go?.main?.App?.AnswerForm(callId, '').catch(() => undefined);
};

/* ---------- 附件 ---------- */

/** 弹出图片选择框,把结果追加到输入区附件列表(失败项提示但不阻断) */
const pickImages = async (): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.PickImages) {
    toastMsg('当前为浏览器预览模式,不支持选择图片');
    return;
  }
  try {
    const list = await go.main.App.PickImages();
    if (!list || list.length === 0) return; // 用户取消
    const bad = list.filter((p) => p.error);
    if (bad.length > 0) toastMsg(bad.map((p) => `${p.name}: ${p.error}`).join('\n'));
    pickedImages.value = [...pickedImages.value, ...list.filter((p) => !p.error)];
  } catch (e) {
    toastMsg(e instanceof Error ? e.message : '选择图片失败');
  }
};

/** 从输入区附件列表移除一张图片 */
const removePickedImage = (path: string): void => {
  pickedImages.value = pickedImages.value.filter((p) => p.path !== path);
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

/** 读取附件内容(HTML 预览;失败返回 null) */
const readAttachment = async (path: string): Promise<string | null> => {
  const go = window.go;
  if (!go?.main?.App?.ReadAttachment || !active.value) return null;
  try {
    const res = await go.main.App.ReadAttachment(active.value.id, path);
    if (res.error) {
      toastMsg(res.error);
      return null;
    }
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
    return r?.error ? null : (r.content || null);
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

/** 状态栏点击工作区 → 资源管理器打开 */
const openWorkspaceInExplorer = () => {
  const go = window.go;
  if (!go?.main?.App?.OpenWorkspaceInExplorer || !active.value?.workspace) return;
  go.main.App.OpenWorkspaceInExplorer(active.value.id).catch(() => undefined);
};

/* 「打开工作区」下拉:可选方式列表由 Go 端探测本机环境后返回,首次展开才请求并缓存 */
const workspaceOpeners = ref<WailsWorkspaceOpener[] | null>(null);

/** 系统资源管理器(恒可用,作为兜底与默认项) */
const explorerOpener = (): WailsWorkspaceOpener => ({ id: 'explorer', name: '资源管理器', kind: 'explorer' });

/** 上次使用的打开方式:记忆在 localStorage,下拉选中后即替换显示 */
const [pickedOpener, setPickedOpener] = useLocalStorage<WailsWorkspaceOpener | null>(OPEN_WORKSPACE_OPENER_KEY, null);

/**
 * 实际生效的打开方式:
 * 尚未检测完本机环境时用记忆值(没有就用资源管理器);
 * 检测完成后若记忆的程序已卸载,自动回退到列表首项(资源管理器)。
 */
const activeOpener = computed<WailsWorkspaceOpener>(() => {
  const list = workspaceOpeners.value;
  const cur = pickedOpener.value;
  if (!list) return cur ?? explorerOpener();
  const hit = cur ? list.find((o) => o.id === cur.id) : undefined;
  return hit ?? list[0] ?? explorerOpener();
});

const loadWorkspaceOpeners = async () => {
  if (workspaceOpeners.value) return;
  const go = window.go;
  if (!go?.main?.App?.ListWorkspaceOpeners) {
    workspaceOpeners.value = [];
    return;
  }
  try {
    workspaceOpeners.value = await go.main.App.ListWorkspaceOpeners();
  } catch {
    workspaceOpeners.value = [];
  }
  // 记忆的程序可能已被卸载:清掉记忆,让 activeOpener 回退到资源管理器
  const cur = pickedOpener.value;
  if (cur && workspaceOpeners.value.some((o) => o.id === cur.id) === false) setPickedOpener(null);
};

/**
 * 用指定方式(资源管理器 / 本机 IDE)打开当前对话工作区。
 * 对话尚未登记工作区时由 Go 端懒创建(打开后把路径回填到对话上,状态栏随之可用),
 * 因此按钮不做禁用;失败一律 toast 出原因,避免「点了没反应」。
 */
const openWorkspaceWith = async (openerId: string) => {
  const go = window.go;
  if (!go?.main?.App?.OpenWorkspaceWith) {
    toastMsg('当前环境不支持打开工作区');
    return;
  }
  const convId = active.value?.id;
  if (!convId) {
    toastMsg('请先创建对话');
    return;
  }
  const found = workspaceOpeners.value?.find((o) => o.id === openerId);
  const target = found ?? (openerId === 'explorer' ? explorerOpener() : null);
  try {
    const res = await go.main.App.OpenWorkspaceWith(convId, openerId);
    if (res?.error) {
      toastMsg(res.error);
      return;
    }
    if (!res?.path) {
      toastMsg('打开工作区失败:未返回工作区路径');
      return;
    }
    /* 打开成功才记住这次选择,失败不改变按钮上显示的打开方式 */
    if (target) setPickedOpener(target);
    /* 打开时 Go 端可能刚创建了默认工作区,回填给对话(状态栏路径随即可用) */
    patchConv(convId, { workspace: res.path });
  } catch {
    toastMsg('打开工作区失败');
  }
};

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

/** 自定义快捷键(打开/关闭设置,可在设置面板录制) */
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

onMounted(() => {
  window.addEventListener('keydown', onKeyB);
  window.addEventListener('keydown', onGlobalKey);
  window.addEventListener('keydown', onCustomKey);
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeyB);
  window.removeEventListener('keydown', onGlobalKey);
  window.removeEventListener('keydown', onCustomKey);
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

/* 主题切换(由 TopBar 触发) */
const toggleTheme = () =>
  persistSettings({ ...settings.value, theme: settings.value.theme === 'dark' ? 'light' : 'dark' });
</script>

<template>
  <TopBar
    :theme="settings.theme"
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
  <div class="flex-1 flex min-h-0">
    <template v-if="!sidebarCollapsed">
      <Sidebar
        :conversations="conversations"
        :active-id="activeId"
        :waitingIds="waitingConvIds"
        :style="{ width: sidebarW + 'px' }"
        :on-open-folder="() => void openFolder()"
        :on-select="selectConv"
        :on-new="newConv"
        :on-delete="deleteConv"
      />
      <div
        class="w-[5px] flex-none cursor-col-resize bg-border relative z-[5] transition-colors hover:bg-status"
        :class="{ 'bg-status': dragging }"
        @pointerdown="startResize"
        title="拖拽调整宽度"
      ></div>
    </template>
    <ChatPane
      ref="chatPaneRef"
      :conv-id="active ? active.id : ''"
      :title="active ? active.title : '新对话'"
      :model="model"
      :model-options="modelOptions"
      :messages="active ? active.messages : []"
      :thinking="convThinking"
      :streaming="activeConvStreaming"
      :align-target="alignTarget"
      :stream-rate="streamRate"
      :tok-rate="tokRate"
      :context-tokens="contextTokens"
      :sidebar-collapsed="sidebarCollapsed"
      :send-shortcut="settings.sendShortcut"
      :on-toggle-sidebar="() => setSidebarCollapsed((v) => !v)"
      :on-clear="clearActive"
      :on-new="newConv"
      :on-new-in-workspace="newConvInWorkspace"
      :workspace-openers="workspaceOpeners"
      :workspace-opener="activeOpener"
      :on-load-workspace-openers="loadWorkspaceOpeners"
      :on-open-workspace-with="openWorkspaceWith"
      :on-model-change="changeModel"
      :on-thinking-change="changeThinking"
      :auto-approve="activeAutoApprove"
      :on-auto-approve-change="changeAutoApprove"
      :on-open-context="() => (contextOpen = true)"
      :on-send="sendMessage"
      :on-stop="() => { if (activeId) stopConvStream(activeId); }"
      :queued="activeId ? queuedFor(activeId) : []"
      :on-send-queued-now="(queueId: string) => { if (activeId) sendQueuedNow(activeId, queueId); }"
      :on-remove-queued="(queueId: string) => { if (activeId) removeQueued(activeId, queueId); }"
      :on-attach="pickImages"
      :attachments="pickedImages"
      :on-remove-attachment="removePickedImage"
      :on-history="() => (historyOpen = true)"
      :on-save-attachment="(path: string) => void saveAttachment(path)"
      :on-read-attachment="readAttachment"
      :on-read-inline-html="readInlineHtml"
      :on-save-folder="(group: string, paths: string[]) => void saveBatchFolder(group, paths)"
      :tool-ask="activeToolAsk"
      :on-answer-tool-ask="answerToolAsk"
      :form-ask="activeFormAsk"
      :form-countdown="activeFormCountdown"
      :on-answer-form="answerForm"
      :on-cancel-form="cancelForm"
      :on-regenerate="regenerate"
      :on-revert-here="askRevertToMsg"
      :on-fork="forkFrom"
      :on-edit-msg="editMsgText"
      :on-delete-msg="deleteMsg"
      :on-reanswer="reanswer"
      :on-open-path="openPath"
    />
  </div>
  <StatusBar
    :model="model"
    :message-count="active ? active.messages.length : 0"
    :group="active ? active.group : ''"
    :has-conversation="!!active"
    :workspace="active?.workspace || ''"
    :usage="active?.usage"
    :context-limit="settings.contextLimit"
    :compress-threshold="settings.compressThreshold"
    :on-open-workspace="openWorkspaceInExplorer"
  />
  <Toast :message="toast" />

  <!-- 设置 / 上下文管理 / 版本历史(懒加载:外层 v-if 控制,仅在打开时创建并拉取 chunk) -->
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
  />
  <ContextManagerModal
    v-if="contextOpen"
    :open="contextOpen"
    :messages="active ? active.messages : []"
    :ctxLimit="resolveContextLimit(model, settings.contextLimit)"
    :compressThreshold="settings.compressThreshold"
    :cutoffMsgId="active?.cutoffMsgId"
    :preview="previewHistory"
    :onClose="() => (contextOpen = false)"
    :onSetCutoff="(msgId) => active && setCutoff(active.id, msgId)"
    :onClearCutoff="() => active && clearCutoff(active.id)"
  />
  <WorkspaceHistoryModal
    v-if="historyOpen && !!active"
    :open="historyOpen && !!active"
    :convId="active ? active.id : ''"
    :onClose="() => (historyOpen = false)"
    :onReverted="handleReverted"
  />

  <!-- 气泡路径点击:文本预览弹层 -->
  <TextPreviewDialog
    v-if="textPreview"
    :title="textPreview.title"
    :content="textPreview.content"
    :truncated="textPreview.truncated"
    :on-close="() => (textPreview = null)"
  />

  <!-- 回退到此回复:确认(其后的对话与代码改动都会丢弃) -->
  <div v-if="pendingRevert" class="overlay" @click="pendingRevert = null">
    <div class="dialog w-[440px]" @click.stop>
      <div class="dialog-head">
        <span>回退到此回复</span>
        <button class="icon-btn" aria-label="关闭" @click="pendingRevert = null">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <p class="set-hint">
          <template v-if="pendingRevert.later > 0">
            这条回复之后的 <strong class="text-text">{{ pendingRevert.later }} 条消息</strong>会被删除,
          </template>
          <template v-else>当前已是最后一条回复,</template>
          <template v-if="pendingRevert.hasCode">
            工作区文件同时回退到这条回复完成时的状态,之后的文件改动
            <strong class="text-text">无法恢复</strong>。
          </template>
          <template v-else>
            该回复没有对应的代码版本,<strong class="text-text">只回退对话</strong>(工作区文件不动)。
          </template>
        </p>
        <div class="flex justify-end gap-2">
          <button class="btn-outline" @click="pendingRevert = null">取消</button>
          <button class="btn-danger" @click="() => void doRevertToMsg()">仍要回退</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 删除对话:内置工作区里还有文件时确认(删除会一并删掉工作内容) -->
  <div v-if="pendingDelete" class="overlay" @click="pendingDelete = null">
    <div class="dialog w-[440px]" @click.stop>
      <div class="dialog-head">
        <span>删除对话</span>
        <button class="icon-btn" aria-label="关闭" @click="pendingDelete = null">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <p class="set-hint">
          「{{ pendingDelete.title }}」的内置工作区里还有
          <strong class="text-text"
            >{{ pendingDelete.impact.files }}{{ pendingDelete.impact.truncated ? '+' : '' }} 个文件</strong
          >,删除对话会一并删除这些工作内容,<strong class="text-text">无法恢复</strong>。
        </p>
        <code class="block my-2.5 px-2.5 py-2 font-mono text-[12.5px] break-all bg-[var(--bg-soft,rgba(128,128,128,0.06))] border border-border rounded-md">{{ pendingDelete.impact.path }}</code>
        <div class="flex justify-end gap-2">
          <button class="btn-outline" @click="pendingDelete = null">取消</button>
          <button class="btn-danger" @click="confirmDeleteConv">仍要删除</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 气泡路径点击:exe 二次确认 -->
  <div v-if="exeConfirmPath" class="overlay" @click="exeConfirmPath = null">
    <div class="dialog w-[420px]" @click.stop>
      <div class="dialog-head">
        <span>确认运行可执行程序</span>
        <button class="icon-btn" aria-label="关闭" @click="exeConfirmPath = null">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <p class="set-hint">点击的路径是可执行程序,运行前请确认其来源可信:</p>
        <code class="block my-2.5 px-2.5 py-2 font-mono text-[12.5px] break-all bg-[var(--bg-soft,rgba(128,128,128,0.06))] border border-border rounded-md">{{ exeConfirmPath }}</code>
        <div class="flex justify-end gap-2">
          <button class="btn-outline" @click="exeConfirmPath = null">取消</button>
          <button class="btn-solid" @click="() => void confirmRunExe()">确认运行</button>
        </div>
      </div>
    </div>
  </div>
</template>
