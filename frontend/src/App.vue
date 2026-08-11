<script setup lang="ts">
/* App 根组件(React App.tsx 的 Vue 版,渐进迁移):
 * 本分支(布局)先接入 TopBar / Sidebar / StatusBar / Toast 与会话管理;
 * 对话主流程(sendPrompt 流式)与弹窗在后续功能分支接入。 */
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue';
import TopBar from './components/TopBar.vue';
import Sidebar from './components/Sidebar.vue';
import StatusBar from './components/StatusBar.vue';
import Toast from './components/Toast.vue';
import { useChatStore } from './composables/useChatStore';
import { useLocalStorage } from './composables/useLocalStorage';
import { fontCss } from './utils/fonts';
import type { Conversation, Settings } from './types';

const MODEL_KEY = 'wrc-chat-model';
const SIDEBAR_KEY = 'wrc-sidebar-w';
const SIDEBAR_COLLAPSED_KEY = 'wrc-sidebar-collapsed';
const MIN_W = 220;
const MAX_W = 400;

let seq = 0;
const uid = () => `id-${Date.now()}-${seq++}`;

function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

const DEFAULT_SETTINGS: Settings = {
  apiServer: 'https://api.deepseek.com/v1',
  apiKey: '',
  defaultModel: '',
  titleModel: '',
  models: [],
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
};

/** 兜底补全设置,防止旧数据缺字段 */
function normalizeSettings(cfg: Partial<Settings> | null | undefined): Settings {
  const base: Settings = { ...DEFAULT_SETTINGS, ...(cfg || {}) };
  if (!base.models) base.models = [];
  if (base.theme !== 'light') base.theme = 'dark';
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
const search = ref('');
const toast = ref<string | null>(null);
const dragging = ref(false);

const conversations = computed(() => chat.value.conversations);
const activeId = computed(() => chat.value.activeId);
const active = computed(() => conversations.value.find((c) => c.id === activeId.value) || null);
/* 模型下拉选项 = 设置中的模型列表 */
const modelOptions = computed(() => settings.value.models);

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

const setSearch = (q: string) => {
  search.value = q;
};

/* ---------- 会话操作 ---------- */
const selectConv = (id: string) => setChat((s) => ({ ...s, activeId: id }));

/** 为新对话登记默认工作区文件夹(G 端创建 %AppData%\nyaachat\workspace\<id>),回填路径 */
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

const newConv = () => {
  const id = uid();
  const conv = makeConv(id);
  setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
  ensureConvWorkspace(id);
  search.value = '';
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

const patchConv = (id: string, patch: Partial<Conversation>) => {
  setChat((s) => ({
    ...s,
    conversations: s.conversations.map((c) => (c.id === id ? { ...c, ...patch } : c)),
  }));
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
  search.value = '';
  toastMsg('已打开文件夹,分叉为新对话');
};

/** 状态栏点击工作区 → 资源管理器打开 */
const openWorkspaceInExplorer = () => {
  const go = window.go;
  if (!go?.main?.App?.OpenWorkspaceInExplorer || !active.value?.workspace) return;
  go.main.App.OpenWorkspaceInExplorer(active.value.id).catch(() => undefined);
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
  <TopBar :theme="settings.theme" :on-toggle-theme="toggleTheme" :on-settings="() => (settingsOpen = true)" />
  <div class="shell">
    <template v-if="!sidebarCollapsed">
      <Sidebar
        :conversations="conversations"
        :active-id="activeId"
        :search="search"
        :style="{ width: sidebarW }"
        :on-search="setSearch"
        :on-select="selectConv"
        :on-new="newConv"
        :on-delete="deleteConv"
      />
      <div class="divider" :class="{ dragging }" @pointerdown="startResize" title="拖拽调整宽度"></div>
    </template>
    <!-- 对话主区:ChatPane 在「对话主流程」功能分支接入 -->
    <main class="chat-area-placeholder"></main>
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
</template>
