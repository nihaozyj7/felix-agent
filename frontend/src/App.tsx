import { useCallback, useEffect, useRef, useState, lazy, Suspense } from 'react';
import type { PointerEvent as ReactPointerEvent } from 'react';
import type { AgentStep, ChatMessage, Conversation, PathInspect, ReplyStats, Settings, TextPreview } from './types';
import { useLocalStorage } from './hooks/useLocalStorage';
import { useChatStore } from './hooks/useChatStore';
import { blocksToText } from './utils/markdown';
import { fontCss, FONT_SIZE_DEFAULT, FONT_SIZE_MAX, FONT_SIZE_MIN } from './utils/fonts';
import { contextLimitFor } from './utils/context';
import { TopBar } from './components/TopBar';
import { Sidebar } from './components/Sidebar';
import { ChatPane } from './components/ChatPane';
import { StatusBar } from './components/StatusBar';
import { Toast } from './components/Toast';
import { ToolAskBar } from './components/ToolAskBar';
import type { ToolAsk } from './components/ToolAskBar';
import { CloseIcon } from './components/icons';
import type { WailsChatMessage, WailsMCPStatus, WailsStreamEvent, WailsUsage, WailsWorkspaceDiff } from './wails.d';

/* 弹窗组件懒加载(首屏不下载,打开时才拉取):
 * SettingsModal/ContextManagerModal/WorkspaceHistoryModal/TextPreviewModal 仅在
 * 打开时渲染,拆成独立 chunk 可显著减少首屏 JS 解析量。 */
const SettingsModal = lazy(() => import('./components/SettingsModal').then((m) => ({ default: m.SettingsModal })));
const ContextManagerModal = lazy(() => import('./components/ContextManagerModal').then((m) => ({ default: m.ContextManagerModal })));
const WorkspaceHistoryModal = lazy(() => import('./components/WorkspaceHistoryModal').then((m) => ({ default: m.WorkspaceHistoryModal })));
const TextPreviewModal = lazy(() => import('./components/TextPreviewModal').then((m) => ({ default: m.TextPreviewModal })));

const MODEL_KEY = 'wrc-chat-model';
const SIDEBAR_KEY = 'wrc-sidebar-w';
const SIDEBAR_COLLAPSED_KEY = 'wrc-sidebar-collapsed';
const SETTINGS_KEY = 'wrc-settings-v1';
const MIN_W = 220;
const MAX_W = 400;
/** 流式渲染:速率统计窗口(ms)、无数据时的兜底速率、单帧字符上限、帧间隔(ms)
 *  MAX_STREAM_RATE:渲染速率钳制上限(防止大 chunk 涌入时瞬间吐字)
 *  STREAM_END_RATE:回复结束后的收尾追平速率(平滑补完剩余内容,不瞬间全量) */
const RATE_WINDOW_MS = 5000;
const STREAM_RATE_FALLBACK = 200;
const MAX_PER_FRAME = 120;
const STREAM_FRAME_MS = 33;
const MAX_STREAM_RATE = 1200;
const STREAM_END_RATE = 800;

let seq = 0;
const uid = () => `id-${Date.now()}-${seq++}`;

function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function short(text: string, n: number): string {
  return text.length > n ? text.slice(0, n) + '…' : text;
}

const DEFAULT_SETTINGS: Settings = {
  apiServer: 'https://api.deepseek.com/v1',
  apiKey: '',
  defaultModel: '',
  titleModel: '',
  models: [],
  fontSize: 14,
  theme: 'dark',
  fontFamily: 'system',
  startMode: 'new',
  uiFontSize: 14,
  bubbleFontSize: 15,
  sendShortcut: 'enter',
  language: '中文',
  historyLimit: 0,
  maxRounds: 50,
  settingsShortcut: { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' },
  defaultThinking: true,
  temperature: 0.7,
  contextLimit: 'auto',
  compressThreshold: 70,
  userProfileEnabled: true,
  permissionMode: 'auto',
  toolPermissions: {},
  disabledTools: [],
  disabledSkills: [],
  mcpServers: [],
  skillDirs: [],
};

/** 兜底补全设置,防止旧数据缺字段 */
function normalizeSettings(cfg: Partial<Settings> | null | undefined): Settings {
  const base: Settings = { ...DEFAULT_SETTINGS, ...(cfg || {}) };
  if (!base.models) base.models = [];
  if (base.theme !== 'light') base.theme = 'dark';
  if (typeof base.fontSize !== 'number' || base.fontSize < FONT_SIZE_MIN || base.fontSize > FONT_SIZE_MAX)
    base.fontSize = FONT_SIZE_DEFAULT;
  if (!base.apiServer) base.apiServer = DEFAULT_SETTINGS.apiServer;
  if (base.defaultModel && !base.models.includes(base.defaultModel)) base.defaultModel = '';
  if (base.titleModel && !base.models.includes(base.titleModel)) base.titleModel = '';
  if (base.startMode !== 'last') base.startMode = 'new';
  /* 外观:界面字号 12-20、气泡字号 12-24,越界回退默认 */
  if (typeof base.uiFontSize !== 'number' || base.uiFontSize < 12 || base.uiFontSize > 20) base.uiFontSize = 14;
  if (typeof base.bubbleFontSize !== 'number' || base.bubbleFontSize < 12 || base.bubbleFontSize > 24)
    base.bubbleFontSize = 15;
  /* 对话行为 */
  if (!base.language || !base.language.trim()) base.language = '中文';
  if (base.sendShortcut !== 'ctrl' && base.sendShortcut !== 'shift') base.sendShortcut = 'enter';
  if (typeof base.historyLimit !== 'number' || base.historyLimit < 0) base.historyLimit = 0;
  /* 单次提问工具循环轮数上限(1-1000,默认 50) */
  if (typeof base.maxRounds !== 'number' || base.maxRounds < 1 || base.maxRounds > 1000) base.maxRounds = 50;
  if (!base.settingsShortcut || !base.settingsShortcut.code) {
    base.settingsShortcut = { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' };
  }
  /* 生成参数 */
  if (typeof base.defaultThinking !== 'boolean') base.defaultThinking = true;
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

export default function App() {
  /* ---------- 持久化状态 ---------- */
  const { chat, setChat, restored: chatRestored } = useChatStore();
  const [model, setModel] = useLocalStorage<string>(MODEL_KEY, '');
  const [sidebarW, setSidebarW] = useLocalStorage<number>(SIDEBAR_KEY, 280);
  const [sidebarCollapsed, setSidebarCollapsed] = useLocalStorage<boolean>(SIDEBAR_COLLAPSED_KEY, false);

  /* ---------- 设置 ---------- */
  /* 初始 theme 从 wrc-theme 镜像读取(index.html 内联脚本同源),避免首帧用默认
   * dark 覆盖内联脚本已预设的浅色主题、造成二次闪烁;真实值随后由 GetConfig 回填。 */
  const [settings, setSettings] = useState<Settings>(() => {
    let theme: Settings['theme'] = DEFAULT_SETTINGS.theme;
    try {
      const t = window.localStorage.getItem('wrc-theme');
      if (t === 'light' || t === 'dark') theme = t;
    } catch {
      /* ignore */
    }
    return { ...DEFAULT_SETTINGS, theme };
  });
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsLoaded, setSettingsLoaded] = useState(false);

  /* ---------- 瞬态状态 ---------- */
  const [search, setSearch] = useState('');
  const [toast, setToast] = useState<string | null>(null);
  /* 气泡路径点击:文本预览弹出层 / exe 二次确认 */
  const [textPreview, setTextPreview] = useState<{ title: string; content: string; truncated: boolean } | null>(null);
  const [exeConfirmPath, setExeConfirmPath] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [streamingActive, setStreamingActive] = useState(false);
  const stopRef = useRef<{ stop: () => void } | null>(null);
  const timerRef = useRef<number | null>(null);
  const [contextOpen, setContextOpen] = useState(false);

  /* agent:工具权限确认 / 版本历史 */
  const [toolAsk, setToolAsk] = useState<ToolAsk | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  /* 对话结束自动 diff(仅本轮展示,不持久化;新一轮开始时清空) */
  const [convDiff, setConvDiff] = useState<{ convId: string; diff: WailsWorkspaceDiff } | null>(null);

  /* 最新状态镜像:供异步事件回调(流式 done/commit)读取最新 conversations */
  const chatRef = useRef(chat);
  chatRef.current = chat;

  const { conversations, activeId } = chat;
  const active = conversations.find((c) => c.id === activeId) || null;

  /** 当前对话的思考模式:对话未手动设置过时,跟随设置中的「新对话默认思考」 */
  const convThinking = active ? (active.thinking !== undefined ? active.thinking : settings.defaultThinking) : settings.defaultThinking;

  /* 模型下拉选项 = 设置中的模型列表 */
  const modelOptions = settings.models;

  /* 输入框 token 预估的「当前上下文」基数:与状态栏 sb-ctx 同源 —— 取最近一次
   * 请求的实际输入 token(lastInputTokens),旧数据缺失时回退到累计输入,
   * 避免字符估算与实际 token 偏差过大。 */
  const contextTokens = active?.usage?.lastInputTokens ?? active?.usage?.inputTokens ?? 0;

  /* ---------- 启动时加载设置并应用 ---------- */
  useEffect(() => {
    const go = window.go;
    if (go?.main?.App?.GetConfig) {
      go.main.App.GetConfig()
        .then((cfg) => {
          const normalized = normalizeSettings(cfg);
          setSettings(normalized);
          /* 与 persistSettings 保持一致:同步主题镜像,供下次启动防闪烁 */
          try {
            window.localStorage.setItem('wrc-theme', normalized.theme);
          } catch {
            /* ignore */
          }
        })
        .catch(() => undefined)
        .finally(() => setSettingsLoaded(true));
    } else {
      try {
        const raw = window.localStorage.getItem(SETTINGS_KEY);
        if (raw) setSettings(normalizeSettings(JSON.parse(raw)));
      } catch {
        /* ignore */
      }
      setSettingsLoaded(true);
    }
  }, []);

  /* 启动时清理上次会话残留的 running 工具步骤:应用在工具执行中被关闭/崩溃时,
   * 收不到流结束事件,localStorage 里会留下永远转圈的步骤;此处一次性标记为中断。
   * 需等 useChatStore 恢复(chatRestored)后再执行,否则恢复的数据会覆盖清理结果。 */
  useEffect(() => {
    if (!chatRestored) return;
    setChat((s) => {
      let dirty = false;
      const conversations = s.conversations.map((c) => {
        const messages = c.messages.map((m) => {
          const steps = m.steps || [];
          if (!steps.some((st) => st.status === 'running')) return m;
          dirty = true;
          return {
            ...m,
            steps: steps.map((st) =>
              st.status === 'running'
                ? {
                    ...st,
                    status: 'error' as const,
                    error: '应用在上次执行中被关闭,工具已中断',
                    durMs: typeof st.ts === 'number' ? Math.max(0, Date.now() - st.ts) : st.durMs,
                  }
                : st
            ),
          };
        });
        return { ...c, messages };
      });
      return dirty ? { ...s, conversations } : s;
    });
    /* 仅启动时执行一次(等恢复完成) */
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chatRestored]);

  /* 应用主题 / 字号 / 字体(CSS 变量):--font-size 作用于界面, --bubble-font-size 仅作用于气泡与历史列表 */
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', settings.theme);
    document.documentElement.style.setProperty('--font-size', `${settings.uiFontSize}px`);
    document.documentElement.style.setProperty('--bubble-font-size', `${settings.bubbleFontSize}px`);
    document.documentElement.style.setProperty('--font-family', fontCss(settings.fontFamily));
  }, [settings.theme, settings.uiFontSize, settings.bubbleFontSize, settings.fontFamily]);

  /* 模型不在可用列表时,回退到默认模型 */
  useEffect(() => {
    if (settingsLoaded && model && !modelOptions.includes(model)) {
      setModel(settings.defaultModel || '');
    }
  }, [settingsLoaded, model, modelOptions, settings.defaultModel, setModel]);

  /* 启动时当前模型为空 → 用默认模型;未设置默认模型则取模型列表第一个(保证发送走真实模型,而非内置兜底) */
  useEffect(() => {
    if (settingsLoaded && !model) {
      const fallback = settings.defaultModel || (modelOptions.length ? modelOptions[0] : '');
      if (fallback) setModel(fallback);
    }
  }, [settingsLoaded, model, settings.defaultModel, modelOptions, setModel]);

  /* 启动时清理残留的流式占位消息(上次运行中断/重启后不再卡在等待回复)。
   * 同样等 chatRestored,避免恢复数据覆盖清理结果。 */
  useEffect(() => {
    if (!chatRestored) return;
    setChat((s) => {
      let dirty = false;
      const conversations = s.conversations.map((c) => {
        if (!c.messages.some((m) => m.streaming)) return c;
        dirty = true;
        return { ...c, messages: c.messages.map((m) => (m.streaming ? { ...m, streaming: false } : m)) };
      });
      return dirty ? { ...s, conversations } : s;
    });
  }, [chatRestored, setChat]);

  /* 启动模式:new → 忽略上次对话,打开新对话;last → 恢复上次关闭时的对话 */
  const startupModeAppliedRef = useRef(false);
  useEffect(() => {
    if (!settingsLoaded || !chatRestored || startupModeAppliedRef.current) return;
    startupModeAppliedRef.current = true;
    if (settings.startMode === 'new' && chat.activeId) {
      setChat((c) => (c.activeId ? { ...c, activeId: null } : c));
    }
  }, [settingsLoaded, chatRestored, settings.startMode, chat.activeId, setChat]);

  /* 清理未完成的回复定时器 */
  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    };
  }, []);

  /* 历史保留:超限自动清理最旧会话(新的在前,裁掉尾部;被裁的是当前激活会话则回退到第一条) */
  useEffect(() => {
    const limit = settings.historyLimit;
    if (!limit || limit <= 0) return;
    setChat((s) => {
      if (s.conversations.length <= limit) return s;
      const keep = s.conversations.slice(0, limit);
      const nextActive = keep.some((c) => c.id === s.activeId) ? s.activeId : keep.length ? keep[0].id : null;
      return { conversations: keep, activeId: nextActive };
    });
  }, [settings.historyLimit, conversations.length, setChat]);

  const toastMsg = (msg: string) => setToast(msg);

  /* ---------- 气泡路径点击打开 ----------
   * 按路径类型分流:目录→资源管理器;exe→二次确认;文本→自带预览层;其他→默认程序。 */
  const openPath = useCallback(async (path: string) => {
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
      setExeConfirmPath(path);
      return;
    }
    if (info.isText) {
      const res: TextPreview = await go.main.App.ReadTextPreview(path);
      if (res.error) {
        toastMsg(res.error);
        return;
      }
      setTextPreview({
        title: path.split(/[\\/]/).pop() || path,
        content: res.content,
        truncated: res.truncated,
      });
      return;
    }
    const err = await go.main.App.OpenExternal(path);
    if (err) toastMsg(err);
  }, []);

  /** 确认后执行 exe */
  const confirmRunExe = useCallback(async () => {
    if (!exeConfirmPath) return;
    const go = window.go;
    if (go?.main?.App?.OpenExternal) {
      const err = await go.main.App.OpenExternal(exeConfirmPath);
      if (err) toastMsg(err);
    }
    setExeConfirmPath(null);
  }, [exeConfirmPath]);

  /* ---------- 设置保存(变更即持久化,静默) ---------- */
  const persistSettings = (data: Settings) => {
    const normalized = normalizeSettings(data);
    setSettings(normalized);
    /* 主题镜像:index.html 内联脚本据此预设 data-theme,防启动闪烁 */
    try {
      window.localStorage.setItem('wrc-theme', normalized.theme);
    } catch {
      /* ignore */
    }
    const go = window.go;
    if (go?.main?.App?.SaveConfig) {
      go.main.App.SaveConfig(normalized).catch(() => toastMsg('设置保存失败'));
    } else {
      try {
        window.localStorage.setItem(SETTINGS_KEY, JSON.stringify(normalized));
      } catch {
        /* ignore */
      }
    }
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

  /* ---------- 会话操作 ---------- */
  const selectConv = (id: string) => setChat((s) => ({ ...s, activeId: id }));

  /** 为新对话登记默认工作区文件夹(G 端创建 %AppData%\nyaachat\workspace\<id>),回填路径 */
  const ensureConvWorkspace = (convId: string) => {
    const go = window.go;
    if (!go?.main?.App?.CreateWorkspace) return;
    go.main.App.CreateWorkspace(convId)
      .then((path) => {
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

  const newConv = () => {
    const id = uid();
    const conv = makeConv(id);
    setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
    setSearch('');
  };

  const deleteConv = (id: string) => {
    setChat((s) => {
      const rest = s.conversations.filter((c) => c.id !== id);
      const nextActive = s.activeId === id ? (rest.length ? rest[0].id : null) : s.activeId;
      return { conversations: rest, activeId: nextActive };
    });
    window.go?.main?.App?.DeleteWorkspace(id).catch(() => undefined);
    toastMsg('已删除对话');
  };

  /** 打开文件夹:选择目录 → 自动分叉一个新对话,工作区设为该文件夹 */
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
    setSearch('');
    toastMsg('已打开文件夹,分叉为新对话');
  };

  const clearActive = () => {
    const c = active;
    if (!c || c.messages.length === 0) return;
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((x) =>
        x.id === s.activeId ? { ...x, messages: [], compacted: undefined } : x
      ),
    }));
    toastMsg('已清空当前对话');
  };

  /* ---------- 消息补丁辅助 ---------- */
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

  /** 工具错误兜底:流结束时把仍在 running 的步骤标记为中断。
   * 触发场景:用户停止 / 模型调用失败(error)/ 事件丢失 —— 这些路径 Go 端不会
   * (或来不及)补发 tool_result,若不做兜底,步骤会永远停留在"转圈"状态。 */
  const finalizeRunningSteps = (convId: string, msgId: string, reason: string) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? {
              ...c,
              messages: c.messages.map((m) => {
                if (m.id !== msgId) return m;
                const steps = m.steps || [];
                if (!steps.some((st) => st.status === 'running')) return m;
                return {
                  ...m,
                  steps: steps.map((st) =>
                    st.status === 'running'
                      ? {
                          ...st,
                          status: 'error',
                          error: reason,
                          durMs: typeof st.ts === 'number' ? Math.max(0, Date.now() - st.ts) : st.durMs,
                        }
                      : st
                  ),
                };
              }),
            }
          : c
      ),
    }));
  };

  const removeMsg = (convId: string, msgId: string) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? { ...c, messages: c.messages.filter((m) => m.id !== msgId), compacted: undefined }
          : c
      ),
    }));
  };

  const patchConv = (convId: string, patch: Partial<Conversation>) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) => (c.id === convId ? { ...c, ...patch } : c)),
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

  /* agent 工具步骤辅助 */
  const addStep = (convId: string, msgId: string, step: AgentStep) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? {
              ...c,
              messages: c.messages.map((m) => {
                if (m.id !== msgId) return m;
                // 同 callId 已存在:合并更新(流中先上报工具名,流结束后补全参数);
                // 保留原状态与时间,避免 running 被覆盖
                if ((m.steps || []).some((st) => st.id === step.id)) {
                  return {
                    ...m,
                    steps: (m.steps || []).map((st) =>
                      st.id === step.id
                        ? {
                            ...st,
                            ...step,
                            status: st.status,
                            time: st.time,
                            ts: st.ts ?? step.ts, // 保留首次起始时间戳,避免被后续事件刷新
                            offset: st.offset ?? step.offset,
                          }
                        : st
                    ),
                  };
                }
                return { ...m, steps: [...(m.steps || []), step] };
              }),
            }
          : c
      ),
    }));
  };

  const updateStep = (convId: string, msgId: string, callId: string, patch: Partial<AgentStep>) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? {
              ...c,
              messages: c.messages.map((m) =>
                m.id === msgId
                  ? {
                      ...m,
                      steps: (m.steps || []).map((st) => {
                        if (st.id !== callId) return st;
                        const merged = { ...st, ...patch };
                        /* 终态时以首次起始时间戳补算调用用时 */
                        if (
                          merged.durMs === undefined &&
                          typeof st.ts === 'number' &&
                          patch.status &&
                          patch.status !== 'running'
                        ) {
                          merged.durMs = Math.max(0, Date.now() - st.ts);
                        }
                        return merged;
                      }),
                    }
                  : m
              ),
            }
          : c
      ),
    }));
  };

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
    }
  ) => {
    const { appendUser, history, isFirst, compacted } = opts;
    /* A1 摘要覆盖条数的累计值:一轮请求可能触发多次压缩(每轮工具循环前检查),事件回写必须基于累计值 */
    let compactedCount = compacted?.count || 0;
    const go = window.go;
    if (!go?.main?.App?.StartStream) {
      toastMsg('当前为浏览器预览模式,请运行 wails dev 使用真实模型');
      return;
    }
    /* 当前对话的思考模式:对话未手动设置过时跟随「新对话默认思考」 */
    const convTh = conversations.find((c) => c.id === convId)?.thinking;
    const thinking = convTh !== undefined ? convTh : settings.defaultThinking;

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
                { id: aiMsgId, role: 'ai', time: nowTime(), text: '', think: '', streaming: true } as ChatMessage,
              ],
            }
          : c
      ),
    }));

    const requestId = uid();
    let acc = ''; // 正文缓冲(收到的全部)
    let thinkAcc = ''; // 思考内容缓冲
    let rendered = 0; // 已渲染的正文长度
    let thinkRendered = 0; // 已渲染的思考长度
    let finished = false; // 已结束(不再接收新 chunk)
    let ending = false; // done 已到、剩余内容追平中(收尾渲染)
    let finishDone = false; // 收尾回调已执行(防重入)
    let finishData: { text: string; think: string; stats?: ReplyStats } | null = null; // done 收尾数据
    let loopTimer: number | null = null;
    let thinkStart = 0; // 思考开始渲染时刻(performance.now)
    let textStart = 0; // 正文开始渲染时刻(思考渲染完成后才计时)
    let rateEvents: { t: number; chars: number }[] = []; // 速率统计窗口
    let smoothedRate = STREAM_RATE_FALLBACK; // 指数平滑后的渲染速率

    /* 动态速率:取最近 5 秒接口实际返回的字符数 / 窗口时长,让动画跟上真实输出;
     * 数据不足时回退兜底速率。
     * 对瞬时速率做指数平滑(α=0.12):接口大块到达时速率只会缓慢爬升,
     * 避免"刚才慢慢打字、突然加速补一大块";收尾期不再平滑(速率已固定为追平值)。 */
    const currentRate = () => {
      const now = performance.now();
      rateEvents = rateEvents.filter((e) => now - e.t <= RATE_WINDOW_MS);
      let total = 0;
      for (const e of rateEvents) total += e.chars;
      const instant = total / (RATE_WINDOW_MS / 1000);
      const target = instant >= 10 ? instant : STREAM_RATE_FALLBACK;
      if (!ending) smoothedRate = smoothedRate + (target - smoothedRate) * 0.12;
      return Math.min(smoothedRate, MAX_STREAM_RATE);
    };

    /* 时间驱动渲染循环:
     * 1) 思考与正文串行——思考未渲染完之前,正文排队等待,避免"思考没输出完正文就抢跑";
     * 2) 各自独立计时,按动态速率逐帧消费,单帧有上限(防掉帧);
     * 3) 行优先:预算内补完最后一行。 */
    const renderLoop = () => {
      loopTimer = null;
      if (finished && !ending) return;
      const now = performance.now();
      const rate = currentRate();

      /* 思考:独立计时,从首个思考 chunk 开始 */
      let thinkPos = thinkRendered;
      if (thinkAcc.length > 0) {
        if (thinkStart === 0) thinkStart = now;
        const kBudget = Math.floor(((now - thinkStart) / 1000) * rate);
        const kCap = Math.min(thinkAcc.length, kBudget, thinkRendered + MAX_PER_FRAME);
        const kl = thinkAcc.lastIndexOf('\n', kCap);
        if (kl > thinkRendered) thinkPos = kl;
        else if (kCap > thinkRendered) thinkPos = kCap;
      }

      /* 正文:思考渲染完成后才开始,独立计时 */
      let textPos = rendered;
      if (thinkPos >= thinkAcc.length && acc.length > 0) {
        if (textStart === 0) {
          textStart = now;
          /* 思考已全部渲染完:通知思考块提前折叠,无需等正文输出完 */
          patchMsg(convId, aiMsgId, { thinkDone: true });
        }
        const tBudget = Math.floor(((now - textStart) / 1000) * rate);
        const tCap = Math.min(acc.length, tBudget, rendered + MAX_PER_FRAME);
        const nl = acc.lastIndexOf('\n', tCap);
        if (nl > rendered) textPos = nl;
        else if (tCap > rendered) textPos = tCap;
      }

      if (textPos > rendered || thinkPos > thinkRendered) {
        rendered = textPos;
        thinkRendered = thinkPos;
        patchMsg(convId, aiMsgId, { text: acc.slice(0, rendered), think: thinkAcc.slice(0, thinkRendered) });
      }
      if (rendered < acc.length || thinkRendered < thinkAcc.length) {
        loopTimer = window.setTimeout(renderLoop, STREAM_FRAME_MS);
      } else if (ending && finishData) {
        /* 收尾:剩余内容已追平,结束流式态(不再瞬间补全剩余文本) */
        finishWith(finishData.text, finishData.think, finishData.stats);
      }
    };
    const ensureLoop = () => {
      if (loopTimer === null && (!finished || ending)) {
        loopTimer = window.setTimeout(renderLoop, STREAM_FRAME_MS);
      }
    };
    const stopLoop = () => {
      if (loopTimer !== null) {
        window.clearTimeout(loopTimer);
        loopTimer = null;
      }
    };
    const flushNow = () => {
      stopLoop();
      rendered = acc.length;
      thinkRendered = thinkAcc.length;
      patchMsg(convId, aiMsgId, { text: acc, think: thinkAcc });
    };

    /* 流式结束收尾:回填最终文本、结束流式态,并触发标题生成与 git 提交。
     * done 时剩余内容可能尚未渲染完,由渲染循环逐帧追平后再调用,
     * 避免"打字机还在慢慢输出,突然补出一大块"。 */
    const finishWith = (finalText: string, finalThink: string, stats?: ReplyStats) => {
      if (finishDone) return;
      finishDone = true;
      ending = false;
      finishData = null;
      stopLoop();
      patchMsg(convId, aiMsgId, {
        text: finalText,
        think: finalThink,
        streaming: false,
        ...(stats ? { stats } : {}),
      });
      /* 兜底:正常结束不应有 running 步骤,但防御事件丢失导致转圈残留 */
      finalizeRunningSteps(convId, aiMsgId, '已中断');
      /* 用量已在每轮 usage 事件实时累加,此处不再累加(done 的 usage 为全部轮次
       * 累计,重复累加会 double-count);仅把 stats 附到消息上。 */

      /* 首条消息 → 用标题模型生成标题与摘要 */
      if (isFirst && settings.titleModel) {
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
          const convNow = chatRef.current.conversations.find((c) => c.id === convId);
          if (!convNow) return;
          go.main.App.CommitWorkspace(convId, convNow.title, convNow.summary, convNow.messages)
            .then((res) => {
              if (res.committed) toastMsg(`已提交版本 ${res.hash.slice(0, 7)}`);
              /* 本轮有文件变更 → 展示在对话末尾(仅本轮,不持久化) */
              if (res.diff && res.diff.files.length > 0) setConvDiff({ convId, diff: res.diff });
            })
            .catch(() => undefined);
        }, 120);
      }
    };

    const unsub = window.runtime?.EventsOn('chat:stream', (ev: WailsStreamEvent) => {
      if (finished || ev.requestId !== requestId) return;
      if (ev.kind === 'chunk') {
        if (ev.thinkDelta) {
          thinkAcc += ev.thinkDelta;
          rateEvents.push({ t: performance.now(), chars: ev.thinkDelta.length });
          ensureLoop();
        }
        if (ev.delta) {
          acc += ev.delta;
          rateEvents.push({ t: performance.now(), chars: ev.delta.length });
          ensureLoop();
        }
      } else if (ev.kind === 'usage') {
        /* 每轮工具调用结束,模型返回具体用量 → 实时累加会话统计。
         * 状态栏的上下文占用(lastInputTokens)与总 token 数随之即时刷新,
         * 不必等整个 agent 循环结束。 */
        if (ev.usage) accumulateUsage(convId, ev.usage);
      } else if (ev.kind === 'done') {
        finished = true; // 停止接收新 chunk
        unsub?.();
        stopRef.current = null;
        setStreamingActive(false);
        const stats: ReplyStats | undefined = ev.usage
          ? {
              promptTokens: ev.usage.promptTokens,
              completionTokens: ev.usage.completionTokens,
              cacheHitTokens: ev.usage.cacheHitTokens,
              cacheMissTokens: ev.usage.cacheMissTokens,
              thinkingTokens: ev.usage.reasoningTokens || 0,
              firstMs: ev.firstMs ?? 0,
              totalMs: ev.totalMs ?? 0,
            }
          : undefined;
        const finalText = ev.content || acc;
        const finalThink = ev.thinkContent ?? thinkAcc;
        if (rendered >= acc.length && thinkRendered >= thinkAcc.length) {
          /* 剩余内容已全部渲染完,直接收尾 */
          finishWith(finalText, finalThink, stats);
        } else {
          /* 剩余内容还没打完:提速追平(仍逐帧连续输出,不瞬间补全),
           * 渲染循环追平后自动调用 finishWith */
          ending = true;
          finishData = { text: finalText, think: finalThink, stats };
          smoothedRate = Math.max(smoothedRate * 2, STREAM_END_RATE);
          ensureLoop();
        }
      } else if (ev.kind === 'error') {
        finished = true;
        unsub?.();
        stopLoop();
        stopRef.current = null;
        setStreamingActive(false);
        setToolAsk(null);
        /* 不删除消息:保留已输出的内容(避免"消息被吞"),标记结束并提示错误 */
        patchMsg(convId, aiMsgId, { text: acc, think: thinkAcc, streaming: false });
        /* 工具错误兜底:模型调用失败结束流时,把该轮已上报但未收到结果的工具标记为中断 */
        finalizeRunningSteps(convId, aiMsgId, '已中断: ' + (ev.error || '模型调用失败'));
        toastMsg(ev.error || '模型调用失败');
      } else if (ev.kind === 'tool_call') {
        /* agent:模型请求调用工具。
         * 先追平已接收正文:工具调用发生前的文字立即全部渲染出来,再显示工具条,
         * 否则打字机还在慢慢输出前半段文字时工具条就被迫贴在其后,看起来像
         * "工具调用被前方文字推着走"。flush 后渲染进度与锚点(acc.length)一致,
         * 工具条落在调用时刻的正确位置;后续正文增量由渲染循环照常续打。 */
        flushNow();
        const step: AgentStep = {
          id: ev.callId || uid(),
          tool: ev.tool || '',
          ...(ev.toolLabel ? { label: ev.toolLabel } : {}),
          args: ev.args,
          status: 'running',
          time: nowTime(),
          ts: Date.now(), /* 起始时间戳:终态时据此计算调用用时 */
          /* 内联锚点:当前已输出的正文字符数 = 工具调用发生处;
           * 流中先上报工具名(此时正文可能只输出了一部分),执行阶段的重复
           * tool_call 事件在 addStep 合并时保留首次记录的 offset。 */
          offset: acc.length,
        };
        addStep(convId, aiMsgId, step);
      } else if (ev.kind === 'tool_result') {
        /* agent:工具执行结果(更新对应步骤;show_files 等携带附件) */
        updateStep(convId, aiMsgId, ev.callId || '', {
          status: ev.error ? (ev.error === '用户拒绝' ? 'denied' : 'error') : 'done',
          result: ev.error ? ev.error : (ev.result || '').slice(0, 3000),
          error: ev.error,
          ...(ev.attachments && ev.attachments.length ? { attachments: ev.attachments } : {}),
        });
      } else if (ev.kind === 'tool_ask') {
        /* agent:写操作需要用户确认(Go 端阻塞等待 AnswerToolAsk) */
        setToolAsk({ callId: ev.callId || '', tool: ev.tool || '', args: ev.args || '' });
      } else if (ev.kind === 'loop_detected') {
        /* 工具调用疑似陷入循环:弹窗让用户决定继续或结束(Go 端阻塞等待 AnswerLoop) */
        const cont = window.confirm('检测到工具调用可能陷入循环(相同的工具反复调用)。\n\n确定(继续) — 继续执行\n取消(结束) — 结束本次对话');
        go.main.App.AnswerLoop(ev.requestId, cont);
      } else if (ev.kind === 'context_compacted') {
        /* 上下文已自动压缩:轻提示;若携带摘要与覆盖条数,回写会话状态,
         * 下次请求直接复用摘要,避免每轮重复压缩同样的旧内容(A1) */
        toastMsg(ev.content || '上下文已自动压缩');
        if (ev.summary && typeof ev.coveredCount === 'number' && ev.coveredCount > 0) {
          compactedCount += ev.coveredCount;
          patchConv(convId, {
            compacted: { summary: ev.summary, count: compactedCount },
          });
        }
      }
    });

    /* 停止生成:取消 Go 请求,保留已输出的内容(全文,不截断到渲染进度) */
    const doStop = () => {
      if (finished) return;
      finished = true;
      unsub?.();
      stopLoop();
      setToolAsk(null);
      go.main.App.StopStream(requestId);
      patchMsg(convId, aiMsgId, { text: acc, think: thinkAcc, streaming: false });
      /* 工具错误兜底:停止生成后 Go 端不再补发 tool_result,把正在执行的工具标记为已停止 */
      finalizeRunningSteps(convId, aiMsgId, '已停止');
      stopRef.current = null;
      setStreamingActive(false);
    };
    stopRef.current = { stop: doStop };
    setStreamingActive(true);

    /* 上下文预算:按当前模型解析窗口上限(auto 按模型表、数字为自定义),随请求传给
     * Go 端做预算检查与摘要压缩触发(0 由 Go 端兜底默认) */
    const maxContextTokens = contextLimitFor(model, settings.contextLimit) ?? 131072;
    go.main.App.StartStream({
      prompt,
      history,
      model,
      convId,
      requestId,
      thinking,
      maxContextTokens,
      compactedSummary: compacted?.summary || '',
      compactedCount,
    });
  };

  /** 消息转模型对话记录 */
  const toWailsMsg = (m: ChatMessage): WailsChatMessage => ({
    role: (m.role === 'user' ? 'user' : 'assistant') as 'user' | 'assistant',
    content: m.role === 'user' ? m.text || '' : blocksToText(m.blocks || []) || m.text || '',
  });

  /** 构建发送给模型的上下文:只包含被勾选携带(inContext !== false)且非空的消息。
   *  空消息(如被中断的流式占位)与 Go 端 buildAgentMessages 的跳过逻辑保持一致,
   *  否则 compacted.count 的「过滤后条数」口径会错位。 */
  const toHistory = (msgs: ChatMessage[]): WailsChatMessage[] =>
    msgs
      .filter((m) => m.inContext !== false && Boolean(m.text || (m.blocks && m.blocks.length)))
      .map(toWailsMsg);

  /* ---------- 发送消息:确定目标会话后走 sendPrompt ---------- */
  const sendMessage = (raw: string) => {
    const text = raw.trim();
    if (!text) return;

    /* 新一轮开始:清掉上一轮末尾的变更 diff(仅本轮展示) */
    setConvDiff(null);

    /* 若上一轮还在生成,先停止它(避免多路并发混淆) */
    if (stopRef.current) stopRef.current.stop();

    let convId = activeId;
    if (!convId || !conversations.some((c) => c.id === convId)) {
      const id = uid();
      const conv = makeConv(id);
      convId = id;
      setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
      ensureConvWorkspace(id);
    }

    const prev = conversations.find((c) => c.id === convId);
    /* A1:早期对话已被压缩为摘要时直接复用——前端全量传历史 + compactedCount,
     * 截断只由后端 buildAgentMessages 做一次,避免双重截断丢历史 */
    const history = toHistory(prev?.messages || []);
    const compacted =
      prev?.compacted && prev.compacted.summary
        ? { summary: prev.compacted.summary, count: Math.min(prev.compacted.count, history.length) }
        : undefined;
    sendPrompt(convId, text, { appendUser: true, history, isFirst: !prev || prev.messages.length === 0, compacted });
  };

  /* ---------- 消息操作 ---------- */

  /** AI 消息:重新生成(删除该回复及其后,用其前一条用户消息重新请求) */
  const regenerate = (convId: string, aiMsgId: string) => {
    if (stopRef.current) stopRef.current.stop();
    const conv = conversations.find((c) => c.id === convId);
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
    const history = toHistory(conv.messages.slice(0, idx));
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId ? { ...c, messages: c.messages.slice(0, idx), compacted: undefined } : c
      ),
    }));
    sendPrompt(convId, prompt, { appendUser: false, history, isFirst: false });
  };

  /** 用户消息:重新回答(保留该用户消息,删除其后回复,重新请求) */
  const reanswer = (convId: string, userMsgId: string) => {
    if (stopRef.current) stopRef.current.stop();
    const conv = conversations.find((c) => c.id === convId);
    if (!conv) return;
    const idx = conv.messages.findIndex((m) => m.id === userMsgId);
    if (idx < 0) return;
    const prompt = conv.messages[idx].text || '';
    if (!prompt) return;
    const history = toHistory(conv.messages.slice(0, idx + 1));
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId ? { ...c, messages: c.messages.slice(0, idx + 1), compacted: undefined } : c
      ),
    }));
    sendPrompt(convId, prompt, { appendUser: false, history, isFirst: false });
  };

  /** 分叉到新对话:复制该消息(含)之前的内容到新会话并激活 */
  const forkFrom = (convId: string, aiMsgId: string) => {
    const conv = conversations.find((c) => c.id === convId);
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
    setSearch('');
    toastMsg('已分叉到新对话');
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
        c.id === activeId
          ? {
              ...c,
              ...(snapshot.title ? { title: snapshot.title } : {}),
              ...(snapshot.summary ? { summary: snapshot.summary } : {}),
              messages: msgs,
              compacted: undefined,
            }
          : c
      ),
    }));
    toastMsg('已回退工作区与对话到该版本');
  };

  /** 编辑消息文本 */
  const editMsgText = (convId: string, msgId: string, text: string) => {
    patchMsg(convId, msgId, { text, blocks: undefined });
  };

  /** 删除单条消息 */
  const deleteMsg = (convId: string, msgId: string) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId ? { ...c, messages: c.messages.filter((m) => m.id !== msgId), compacted: undefined } : c
      ),
    }));
  };

  /* ---------- 上下文管理 ---------- */

  /** 清空会话的压缩摘要状态:消息结构/过滤变化后,旧的 count 口径不再可靠 */
  const clearCompacted = (convId: string) => patchConv(convId, { compacted: undefined });

  const toggleMsgContext = (convId: string, msgId: string, inContext: boolean) => {
    patchMsg(convId, msgId, { inContext });
    clearCompacted(convId); // 过滤变化 → compacted.count 口径失效,重新压缩
  };

  const setAllContext = (convId: string, inContext: boolean) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId ? { ...c, messages: c.messages.map((m) => ({ ...m, inContext })), compacted: undefined } : c
      ),
    }));
  };

  /* ---------- 模型 / 思考 ---------- */
  const changeModel = (name: string) => {
    setModel(name);
    toastMsg(`已切换到 ${name || '默认模型'}`);
  };
  const changeThinking = (on: boolean) => {
    /* 只对当前对话生效:写入对话自身的 thinking,不影响其他对话与「新对话默认」 */
    if (!active) return;
    patchConv(active.id, { thinking: on });
    toastMsg(on ? '该对话思考模式已开启' : '该对话思考模式已关闭');
  };

  /* ---------- 工具权限确认(ask 模式) ---------- */
  const answerToolAsk = (callId: string, allow: boolean) => {
    setToolAsk(null);
    window.go?.main?.App?.AnswerToolAsk(callId, allow).catch(() => undefined);
  };

  /* ---------- 设置面板的 MCP / 技能回调 ---------- */
  const refreshMCP = async (): Promise<WailsMCPStatus[]> => {
    const go = window.go;
    if (!go?.main?.App?.RefreshMCP) {
      throw new Error('浏览器预览模式不支持 MCP');
    }
    return go.main.App.RefreshMCP();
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

  /* ---------- 侧栏折叠(Ctrl+B) ---------- */
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b') {
        e.preventDefault(); // 阻止浏览器默认加粗
        setSidebarCollapsed((v) => !v);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [setSidebarCollapsed]);

  /* ---------- 全局快捷键:新建会话(Ctrl+N)、打开设置(Ctrl+,) ---------- */
  const newConvRef = useRef(newConv);
  newConvRef.current = newConv;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey;
      if (!mod || e.shiftKey || e.altKey) return;
      /* 输入框内不触发,避免误开设置 / 误丢输入内容 */
      const t = e.target as HTMLElement | null;
      if (t && t.closest('input, textarea, select, [contenteditable]')) return;
      if (e.key.toLowerCase() === 'n') {
        e.preventDefault();
        newConvRef.current();
      } else if (e.key === ',') {
        e.preventDefault();
        setSettingsOpen((v) => !v);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [setSettingsOpen]);

  /* ---------- 自定义快捷键(打开/关闭设置,可在设置面板录制) ---------- */
  useEffect(() => {
    const sc = settings.settingsShortcut;
    if (!sc?.code) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.code !== sc.code) return;
      if (!!e.ctrlKey !== !!sc.ctrl || !!e.altKey !== !!sc.alt || !!e.shiftKey !== !!sc.shift || !!e.metaKey !== !!sc.meta)
        return;
      /* 输入框内不触发,避免打字/编辑时误开设置 */
      const t = e.target as HTMLElement | null;
      if (t && (t.closest('input, textarea, select, [contenteditable]'))) return;
      e.preventDefault();
      setSettingsOpen((v) => !v);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [settings.settingsShortcut, setSettingsOpen]);

  /* ---------- 侧栏拖拽 ---------- */
  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const startX = e.clientX;
    const startW = sidebarW;
    setDragging(true);
    const onMove = (ev: PointerEvent) => {
      const w = Math.max(MIN_W, Math.min(MAX_W, startW + ev.clientX - startX));
      setSidebarW(w);
    };
    const onUp = () => {
      setDragging(false);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  };

  /** 保存附件到用户选择位置 */
  const saveAttachment = async (path: string): Promise<void> => {
    const go = window.go;
    if (!go?.main?.App?.SaveAttachment || !active) return;
    try {
      const saved = await go.main.App.SaveAttachment(active.id, path);
      if (saved) toastMsg(`已保存到 ${saved}`);
    } catch {
      toastMsg('附件保存失败');
    }
  };

  /** 读取附件内容(HTML 预览;失败返回 null) */
  const readAttachment = async (path: string): Promise<string | null> => {
    const go = window.go;
    if (!go?.main?.App?.ReadAttachment || !active) return null;
    try {
      const res = await go.main.App.ReadAttachment(active.id, path);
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
    if (!go?.main?.App?.ReadInlineHtml || !active) return null;
    try {
      const r = await go.main.App.ReadInlineHtml(active.id, path);
      return r?.error ? null : (r.content || null);
    } catch {
      return null;
    }
  };

  /** 状态栏点击工作区 → 资源管理器打开 */
  const openWorkspaceInExplorer = () => {
    const go = window.go;
    if (!go?.main?.App?.OpenWorkspaceInExplorer || !active?.workspace) return;
    go.main.App.OpenWorkspaceInExplorer(active.id).catch(() => undefined);
  };

  /** 把一批展示附件整体另存为一个文件夹 */
  const saveBatchFolder = async (group: string, paths: string[]): Promise<void> => {
    const go = window.go;
    if (!go?.main?.App?.SaveBatchFolder || !active) return;
    try {
      const res = await go.main.App.SaveBatchFolder(active.id, group, paths);
      if (res.error) {
        if (res.error !== '已取消') toastMsg(res.error);
      } else {
        toastMsg(`已保存到 ${res.path}`);
      }
    } catch {
      toastMsg('保存文件夹失败');
    }
  };

  return (
    <>
      <TopBar
        theme={settings.theme}
        onToggleTheme={() =>
          persistSettings({ ...settings, theme: settings.theme === 'dark' ? 'light' : 'dark' })
        }
        onSettings={() => setSettingsOpen(true)}
      />
      <div className="shell">
        {!sidebarCollapsed && (
          <>
            <Sidebar
              conversations={conversations}
              activeId={activeId}
              search={search}
              style={{ width: sidebarW }}
              onSearch={setSearch}
              onSelect={selectConv}
              onNew={newConv}
              onDelete={deleteConv}
            />
            <div className={`divider ${dragging ? 'dragging' : ''}`} onPointerDown={startResize} title="拖拽调整宽度"></div>
          </>
        )}
        <ChatPane
          convId={active ? active.id : ''}
          title={active ? active.title : '新对话'}
          model={model}
          modelOptions={modelOptions}
          messages={active ? active.messages : []}
          thinking={convThinking}
          streaming={streamingActive}
          contextTokens={contextTokens}
          sidebarCollapsed={sidebarCollapsed}
          convDiff={convDiff}
          sendShortcut={settings.sendShortcut}
          onToggleSidebar={() => setSidebarCollapsed((v) => !v)}
          onClear={clearActive}
          onNew={newConv}
          onModelChange={changeModel}
          onThinkingChange={changeThinking}
          onOpenContext={() => setContextOpen(true)}
          onSend={sendMessage}
          onStop={() => stopRef.current?.stop()}
          onAttach={() => toastMsg('选择文件的功能即将上线')}
          onOpenFolder={() => void openFolder()}
          onHistory={() => setHistoryOpen(true)}
          onSaveAttachment={(path) => void saveAttachment(path)}
          onReadAttachment={readAttachment}
          onReadInlineHtml={readInlineHtml}
          onSaveFolder={(group, paths) => void saveBatchFolder(group, paths)}
          toolAsk={toolAsk}
          onAnswerToolAsk={(callId, allow) => answerToolAsk(callId, allow)}
          onRegenerate={regenerate}
          onFork={forkFrom}
          onEditMsg={editMsgText}
          onDeleteMsg={deleteMsg}
          onReanswer={reanswer}
          onOpenPath={openPath}
        />
      </div>
      <StatusBar
        model={model}
        messageCount={active ? active.messages.length : 0}
        group={active ? active.group : ''}
        hasConversation={!!active}
        workspace={active?.workspace || ''}
        usage={active?.usage}
        contextLimit={settings.contextLimit}
        compressThreshold={settings.compressThreshold}
        onOpenWorkspace={openWorkspaceInExplorer}
      />
      <Toast message={toast} />
      <Suspense fallback={null}>
        <SettingsModal
          open={settingsOpen}
          initial={settings}
          onClose={() => setSettingsOpen(false)}
          onSave={persistSettings}
          onFetchModels={fetchModels}
          onRefreshMCP={refreshMCP}
          onListSkills={listSkills}
          onDefaultSkillDir={defaultSkillDir}
          onBrowseFolder={browseFolder}
          onOpenDir={openSkillDir}
        />
        <ContextManagerModal
          open={contextOpen}
          messages={active ? active.messages : []}
          onClose={() => setContextOpen(false)}
          onToggleMsg={(msgId, inContext) => active && toggleMsgContext(active.id, msgId, inContext)}
          onSetAll={(inContext) => active && setAllContext(active.id, inContext)}
        />
        <WorkspaceHistoryModal
          open={historyOpen && !!active}
          convId={active ? active.id : ''}
          onClose={() => setHistoryOpen(false)}
          onReverted={handleReverted}
        />
        <TextPreviewModal
          open={!!textPreview}
          title={textPreview?.title || ''}
          content={textPreview?.content || ''}
          truncated={textPreview?.truncated || false}
          onClose={() => setTextPreview(null)}
        />
      </Suspense>
      {exeConfirmPath && (
        <div className="overlay" onClick={() => setExeConfirmPath(null)}>
          <div className="dialog exe-confirm-dialog" onClick={(e) => e.stopPropagation()}>
            <div className="dialog-head">
              <span>确认运行可执行程序</span>
              <button className="icon-btn" aria-label="关闭" onClick={() => setExeConfirmPath(null)}>
                <CloseIcon />
              </button>
            </div>
            <div className="dialog-body">
              <p className="set-hint">点击的路径是可执行程序,运行前请确认其来源可信:</p>
              <code className="exe-confirm-path">{exeConfirmPath}</code>
              <div className="exe-confirm-actions">
                <button className="btn-outline" onClick={() => setExeConfirmPath(null)}>
                  取消
                </button>
                <button className="btn-solid" onClick={() => void confirmRunExe()}>
                  确认运行
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
