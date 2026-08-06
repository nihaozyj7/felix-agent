import { useEffect, useMemo, useRef, useState } from 'react';
import type { PointerEvent as ReactPointerEvent } from 'react';
import type { ChatMessage, Conversation, ReplyStats, Settings } from './types';
import { useLocalStorage } from './hooks/useLocalStorage';
import { blocksToText } from './utils/markdown';
import { fontCss, FONT_SIZE_DEFAULT, FONT_SIZE_MAX, FONT_SIZE_MIN } from './utils/fonts';
import { TopBar } from './components/TopBar';
import { Sidebar } from './components/Sidebar';
import { ChatPane } from './components/ChatPane';
import { StatusBar } from './components/StatusBar';
import { Toast } from './components/Toast';
import { SettingsModal } from './components/SettingsModal';
import { ContextManagerModal } from './components/ContextManagerModal';
import type { WailsChatMessage, WailsStreamEvent } from './wails.d';

const STORE_KEY = 'wrc-chat-state-v1';
const MODEL_KEY = 'wrc-chat-model';
const THINKING_KEY = 'wrc-chat-thinking';
const SIDEBAR_KEY = 'wrc-sidebar-w';
const SIDEBAR_COLLAPSED_KEY = 'wrc-sidebar-collapsed';
const SETTINGS_KEY = 'wrc-settings-v1';
const MIN_W = 220;
const MAX_W = 400;
/** 流式渲染:速率统计窗口(ms)、无数据时的兜底速率、单帧字符上限、帧间隔(ms) */
const RATE_WINDOW_MS = 5000;
const STREAM_RATE_FALLBACK = 200;
const MAX_PER_FRAME = 200;
const STREAM_FRAME_MS = 33;

let seq = 0;
const uid = () => `id-${Date.now()}-${seq++}`;

function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function short(text: string, n: number): string {
  return text.length > n ? text.slice(0, n) + '…' : text;
}

interface ChatState {
  conversations: Conversation[];
  activeId: string | null;
}

const makeSeed = (): ChatState => ({ conversations: [], activeId: null });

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
  return base;
}

export default function App() {
  /* ---------- 持久化状态 ---------- */
  const [chat, setChat] = useLocalStorage<ChatState>(STORE_KEY, makeSeed);
  const [model, setModel] = useLocalStorage<string>(MODEL_KEY, '');
  const [thinking, setThinking] = useLocalStorage<boolean>(THINKING_KEY, true);
  const [sidebarW, setSidebarW] = useLocalStorage<number>(SIDEBAR_KEY, 280);
  const [sidebarCollapsed, setSidebarCollapsed] = useLocalStorage<boolean>(SIDEBAR_COLLAPSED_KEY, false);

  /* ---------- 设置 ---------- */
  const [settings, setSettings] = useState<Settings>(DEFAULT_SETTINGS);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsLoaded, setSettingsLoaded] = useState(false);

  /* ---------- 瞬态状态 ---------- */
  const [search, setSearch] = useState('');
  const [toast, setToast] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [streamingActive, setStreamingActive] = useState(false);
  const stopRef = useRef<{ stop: () => void } | null>(null);
  const timerRef = useRef<number | null>(null);
  const [contextOpen, setContextOpen] = useState(false);

  const { conversations, activeId } = chat;
  const active = conversations.find((c) => c.id === activeId) || null;

  /* 模型下拉选项 = 设置中的模型列表 */
  const modelOptions = settings.models;

  /** 当前携带上下文的 token 预估:发送请求时将携带的消息(按勾选过滤)文本折算,
   *  实时反映历史消息、上下文勾选与输入框变化,非单纯文本框字数。 */
  const carriedContextTokens = useMemo(() => {
    if (!active) return 0;
    let chars = 0;
    for (const m of active.messages) {
      if (m.inContext === false) continue;
      chars += (m.role === 'user' ? m.text || '' : blocksToText(m.blocks || []) || m.text || '').length;
    }
    return Math.round(chars * 0.9);
  }, [active]);

  /* ---------- 启动时加载设置并应用 ---------- */
  useEffect(() => {
    const go = window.go;
    if (go?.main?.App?.GetConfig) {
      go.main.App.GetConfig()
        .then((cfg) => setSettings(normalizeSettings(cfg)))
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

  /* 应用主题 / 字号 / 字体(CSS 变量) */
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', settings.theme);
    document.documentElement.style.setProperty('--font-size', `${settings.fontSize}px`);
    document.documentElement.style.setProperty('--font-family', fontCss(settings.fontFamily));
  }, [settings.theme, settings.fontSize, settings.fontFamily]);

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

  /* 启动时清理残留的流式占位消息(上次运行中断/重启后不再卡在等待回复) */
  useEffect(() => {
    setChat((s) => {
      let dirty = false;
      const conversations = s.conversations.map((c) => {
        if (!c.messages.some((m) => m.streaming)) return c;
        dirty = true;
        return { ...c, messages: c.messages.map((m) => (m.streaming ? { ...m, streaming: false } : m)) };
      });
      return dirty ? { ...s, conversations } : s;
    });
  }, [setChat]);

  /* 启动模式:new → 忽略上次对话,打开新对话;last → 恢复上次关闭时的对话 */
  const startupModeAppliedRef = useRef(false);
  useEffect(() => {
    if (!settingsLoaded || startupModeAppliedRef.current) return;
    startupModeAppliedRef.current = true;
    if (settings.startMode === 'new' && chat.activeId) {
      setChat((c) => (c.activeId ? { ...c, activeId: null } : c));
    }
  }, [settingsLoaded, settings.startMode, chat.activeId, setChat]);

  /* 清理未完成的回复定时器 */
  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    };
  }, []);

  const toastMsg = (msg: string) => setToast(msg);

  /* ---------- 设置保存(变更即持久化,静默) ---------- */
  const persistSettings = (data: Settings) => {
    const normalized = normalizeSettings(data);
    setSettings(normalized);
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

  const newConv = () => {
    const id = uid();
    const conv: Conversation = {
      id,
      title: '新对话',
      group: '今天',
      time: nowTime(),
      summary: '开始一段新的对话',
      messages: [],
    };
    setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    setSearch('');
  };

  const deleteConv = (id: string) => {
    setChat((s) => {
      const rest = s.conversations.filter((c) => c.id !== id);
      const nextActive = s.activeId === id ? (rest.length ? rest[0].id : null) : s.activeId;
      return { conversations: rest, activeId: nextActive };
    });
    toastMsg('已删除对话');
  };

  const clearActive = () => {
    const c = active;
    if (!c || c.messages.length === 0) return;
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((x) => (x.id === s.activeId ? { ...x, messages: [] } : x)),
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

  const removeMsg = (convId: string, msgId: string) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId ? { ...c, messages: c.messages.filter((m) => m.id !== msgId) } : c
      ),
    }));
  };

  const patchConv = (convId: string, patch: Partial<Conversation>) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) => (c.id === convId ? { ...c, ...patch } : c)),
    }));
  };

  /* ---------- 流式请求核心:向指定会话发起一次回复(可省略追加用户消息) ---------- */
  const sendPrompt = (
    convId: string,
    prompt: string,
    opts: { appendUser: boolean; history: WailsChatMessage[]; isFirst: boolean }
  ) => {
    const { appendUser, history, isFirst } = opts;
    const go = window.go;
    if (!go?.main?.App?.StartStream) {
      toastMsg('当前为浏览器预览模式,请运行 wails dev 使用真实模型');
      return;
    }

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
    let finished = false;
    let loopTimer: number | null = null;
    let thinkStart = 0; // 思考开始渲染时刻(performance.now)
    let textStart = 0; // 正文开始渲染时刻(思考渲染完成后才计时)
    let rateEvents: { t: number; chars: number }[] = []; // 速率统计窗口

    /* 动态速率:取最近 5 秒接口实际返回的字符数 / 窗口时长,让动画跟上真实输出;
     * 数据不足时回退兜底速率。 */
    const currentRate = () => {
      const now = performance.now();
      rateEvents = rateEvents.filter((e) => now - e.t <= RATE_WINDOW_MS);
      let total = 0;
      for (const e of rateEvents) total += e.chars;
      const rate = total / (RATE_WINDOW_MS / 1000);
      return rate >= 10 ? rate : STREAM_RATE_FALLBACK;
    };

    /* 时间驱动渲染循环:
     * 1) 思考与正文串行——思考未渲染完之前,正文排队等待,避免"思考没输出完正文就抢跑";
     * 2) 各自独立计时,按动态速率逐帧消费,单帧有上限(防掉帧);
     * 3) 行优先:预算内补完最后一行。 */
    const renderLoop = () => {
      loopTimer = null;
      if (finished) return;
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
      }
    };
    const ensureLoop = () => {
      if (loopTimer === null && !finished) {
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
      } else if (ev.kind === 'done') {
        finished = true;
        unsub?.();
        stopLoop();
        stopRef.current = null;
        setStreamingActive(false);
        const stats: ReplyStats | undefined = ev.usage
          ? {
              promptTokens: ev.usage.promptTokens,
              completionTokens: ev.usage.completionTokens,
              cacheHitTokens: ev.usage.cacheHitTokens,
              cacheMissTokens: ev.usage.cacheMissTokens,
              firstMs: ev.firstMs ?? 0,
              totalMs: ev.totalMs ?? 0,
            }
          : undefined;
        patchMsg(convId, aiMsgId, {
          text: ev.content ?? acc,
          think: ev.thinkContent ?? thinkAcc,
          streaming: false,
          stats,
        });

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
      } else if (ev.kind === 'error') {
        finished = true;
        unsub?.();
        stopLoop();
        stopRef.current = null;
        setStreamingActive(false);
        removeMsg(convId, aiMsgId);
        toastMsg(ev.error || '模型调用失败');
      }
    });

    /* 停止生成:取消 Go 请求,保留已输出的内容 */
    const doStop = () => {
      if (finished) return;
      finished = true;
      unsub?.();
      stopLoop();
      go.main.App.StopStream(requestId);
      patchMsg(convId, aiMsgId, { text: acc.slice(0, rendered), think: thinkAcc, streaming: false });
      stopRef.current = null;
      setStreamingActive(false);
    };
    stopRef.current = { stop: doStop };
    setStreamingActive(true);

    go.main.App.StartStream({ prompt, history, model, convId, requestId, thinking });
  };

  /** 消息转模型对话记录 */
  const toWailsMsg = (m: ChatMessage): WailsChatMessage => ({
    role: (m.role === 'user' ? 'user' : 'assistant') as 'user' | 'assistant',
    content: m.role === 'user' ? m.text || '' : blocksToText(m.blocks || []) || m.text || '',
  });

  /** 构建发送给模型的上下文:只包含被勾选携带(inContext !== false)的消息 */
  const toHistory = (msgs: ChatMessage[]): WailsChatMessage[] =>
    msgs.filter((m) => m.inContext !== false).map(toWailsMsg);

  /* ---------- 发送消息:确定目标会话后走 sendPrompt ---------- */
  const sendMessage = (raw: string) => {
    const text = raw.trim();
    if (!text) return;

    /* 若上一轮还在生成,先停止它(避免多路并发混淆) */
    if (stopRef.current) stopRef.current.stop();

    let convId = activeId;
    if (!convId || !conversations.some((c) => c.id === convId)) {
      const id = uid();
      const conv: Conversation = {
        id,
        title: '新对话',
        group: '今天',
        time: nowTime(),
        summary: '开始一段新的对话',
        messages: [],
      };
      convId = id;
      setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    }

    const prev = conversations.find((c) => c.id === convId);
    const history = prev ? toHistory(prev.messages) : [];
    sendPrompt(convId, text, { appendUser: true, history, isFirst: !prev || prev.messages.length === 0 });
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
      conversations: s.conversations.map((c) => (c.id === convId ? { ...c, messages: c.messages.slice(0, idx) } : c)),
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
      conversations: s.conversations.map((c) => (c.id === convId ? { ...c, messages: c.messages.slice(0, idx + 1) } : c)),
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
    const newConv: Conversation = {
      id,
      title: conv.title,
      group: '今天',
      time: nowTime(),
      summary: conv.summary,
      messages: base.map((m) => ({ ...m })),
    };
    setChat((s) => ({ conversations: [newConv, ...s.conversations], activeId: id }));
    setSearch('');
    toastMsg('已分叉到新对话');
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
        c.id === convId ? { ...c, messages: c.messages.filter((m) => m.id !== msgId) } : c
      ),
    }));
  };

  /* ---------- 上下文管理 ---------- */
  const toggleMsgContext = (convId: string, msgId: string, inContext: boolean) => {
    patchMsg(convId, msgId, { inContext });
  };

  const setAllContext = (convId: string, inContext: boolean) => {
    setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId ? { ...c, messages: c.messages.map((m) => ({ ...m, inContext })) } : c
      ),
    }));
  };

  /* ---------- 模型 / 思考 ---------- */
  const changeModel = (name: string) => {
    setModel(name);
    toastMsg(`已切换到 ${name || '默认模型'}`);
  };
  const changeThinking = (on: boolean) => {
    setThinking(on);
    toastMsg(on ? '思考模式已开启' : '思考模式已关闭');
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
          thinking={thinking}
          streaming={streamingActive}
          contextTokens={carriedContextTokens}
          sidebarCollapsed={sidebarCollapsed}
          onToggleSidebar={() => setSidebarCollapsed((v) => !v)}
          onClear={clearActive}
          onNew={newConv}
          onModelChange={changeModel}
          onThinkingChange={changeThinking}
          onOpenContext={() => setContextOpen(true)}
          onSend={sendMessage}
          onStop={() => stopRef.current?.stop()}
          onAttach={() => toastMsg('选择文件的功能即将上线')}
          onRegenerate={regenerate}
          onFork={forkFrom}
          onEditMsg={editMsgText}
          onDeleteMsg={deleteMsg}
          onReanswer={reanswer}
        />
      </div>
      <StatusBar
        model={model}
        messageCount={active ? active.messages.length : 0}
        group={active ? active.group : ''}
        hasConversation={!!active}
      />
      <Toast message={toast} />
      <SettingsModal
        open={settingsOpen}
        initial={settings}
        onClose={() => setSettingsOpen(false)}
        onSave={persistSettings}
        onFetchModels={fetchModels}
      />
      <ContextManagerModal
        open={contextOpen}
        messages={active ? active.messages : []}
        onClose={() => setContextOpen(false)}
        onToggleMsg={(msgId, inContext) => active && toggleMsgContext(active.id, msgId, inContext)}
        onSetAll={(inContext) => active && setAllContext(active.id, inContext)}
      />
    </>
  );
}
