<script setup lang="ts">
import { type Component, ref, computed, watch, nextTick, onBeforeUnmount } from 'vue';
import type { MCPServer, MCPStatus, MobileWebStatus, OCRStatus, PromptInfo, Settings, Skill } from '../types';
import ModelPicker from './ModelPicker.vue';
import { COLLAB_MAX_AGENTS_CEILING, type ThinkingLevel } from '../types';
import {
  BellIcon, BotIcon, ChatBubbleIcon, CheckIcon, CloseIcon, CodeIcon, CompressIcon, EditIcon, EyeIcon, EyeOffIcon,
  FileIcon, FolderIcon, ForkIcon, ImageIcon, LayersIcon, ListBoxIcon, MoonIcon, PhoneIcon, RestoreIcon,
  SearchIcon, SettingsIcon, SparkIcon, SpeedIcon, SunIcon, ToolIcon, TrashIcon, XSmallIcon,
} from './icons';
import SettingsGroup from './SettingsGroup.vue';
import PromptsPanel from './PromptsPanel.vue';
import FontPicker from './FontPicker.vue';
import { SOUND_STYLES, previewSound } from '../utils/notification';
import { useSettingsScan } from '../composables/useSettingsScan';
import { builtinContextLimit, fmtTokens, parseTokenCount } from '../utils/context';
import { shellToolName, toolLabel } from '../utils/toolNames';
import { errText } from '../utils/format';
import { copyText } from '../utils/clipboard';
import type { ModelContexts } from '../utils/context';
import type { SoundStyle } from '../utils/notification';

const props = defineProps<{
  open: boolean;
  initial: Settings;
  onClose: () => void;
  onSave: (data: Settings) => void | Promise<void>;
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>;
  /** MCP:刷新连接并返回状态 */
  onRefreshMCP: () => Promise<MCPStatus[]>;
  /** 技能:扫描列表 */
  onListSkills: () => Promise<Skill[]>;
  /** 技能:默认目录(始终扫描) */
  onDefaultSkillDir: () => Promise<string>;
  /** 选择文件夹(浏览器模式返回 null) */
  onBrowseFolder: () => Promise<string | null>;
  /** 技能:在系统资源管理器中打开目录 */
  onOpenDir: (path: string) => void;
  /** 提示词:列出全部可编辑片段 */
  onListPrompts: () => Promise<PromptInfo[]>;
  /** 提示词:保存覆盖 */
  onSavePrompt: (key: string, text: string) => Promise<void>;
  /** 提示词:重置为出厂默认 */
  onResetPrompt: (key: string) => Promise<void>;
  /** 提示词:样例变量渲染预览 */
  onPreviewPrompt: (key: string, text: string) => Promise<string>;
  /** 提示词:导出整份文件(返回路径) */
  onExportPrompts: () => Promise<string>;
  /** 提示词:文件所在目录(展示 + 打开) */
  promptDir: string;
  onToggleMobileWeb: (enabled: boolean) => Promise<MobileWebStatus>;
  /** 手机局域网访问:当前状态(候选链接 + 防火墙提示);服务未开启时 urls 为空 */
  onMobileWebStatus: () => Promise<MobileWebStatus>;
  /** 再次尝试放行防火墙(不换口令) */
  onRetryMobileWebFirewall: () => Promise<MobileWebStatus>;
}>();

/** 最大协同 agent 数的滑杆刻度:0(关闭)~满档,每档一个刻度 */
const COLLAB_MAX_AGENT_TICKS = Array.from({ length: COLLAB_MAX_AGENTS_CEILING + 1 }, (_, i) => i);

/** 设置分区(顶部标签页:每个标签页独立内容,互斥显示) */
const SET_TABS = [
  { key: 'basic', label: '通用', icon: SettingsIcon },
  { key: 'chat', label: '对话', icon: ChatBubbleIcon },
  { key: 'models', label: '模型', icon: BotIcon },
  { key: 'tools', label: '工具', icon: ToolIcon },
  { key: 'mcpskills', label: 'MCP 与技能', icon: SparkIcon },
  { key: 'prompts', label: '提示词', icon: FileIcon },
  { key: 'system', label: '系统', icon: LayersIcon },
] as const;
type SetTabKey = (typeof SET_TABS)[number]['key'];

/* ---- MCP 编辑表单草稿 ---- */
interface MCPServerDraft {
  name: string;
  type: 'stdio' | 'http' | 'sse';
  command: string;
  args: string;
  env: string; // KEY=VALUE 每行
  url: string;
  headers: string; // KEY=VALUE 每行
}

const emptyServerDraft = (): MCPServerDraft => ({
  name: '',
  type: 'stdio',
  command: '',
  args: '',
  env: '',
  url: '',
  headers: '',
});

const parseKV = (text: string): Record<string, string> => {
  const out: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf('=');
    if (i > 0) out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  }
  return out;
};

const kvToText = (kv?: Record<string, string>): string =>
  kv ? Object.entries(kv).map(([k, v]) => `${k}=${v}`).join('\n') : '';

/* ---- 内置工具清单(设置界面开关用;readOnly 只影响权限下拉是否可用) ---- */
/* 命令执行工具的实时工具名 = 本机 shell 名(pwsh/powershell/cmd/sh):权限与禁用
 * 开关都按工具名存,写死旧名 run_command 会导致设置对它不生效 */
interface ToolSetting {
  name: string;
  desc: string;
  readOnly?: boolean;
  alwaysAsk?: boolean;
  alwaysAuto?: boolean;
}

interface ToolGroup {
  title: string;
  icon: Component;
  tools: ToolSetting[];
  includeOcr?: boolean;
}

const toolGroups = computed<ToolGroup[]>(() => [
  {
    title: '文件与检索', icon: FolderIcon,
    tools: [
      { name: 'ls', desc: '列出目录内容，支持递归、文件名、路径和类型过滤和分页', readOnly: true },
      { name: 'read', desc: '分段读取文本文件，支持指定行号和超长行续读', readOnly: true },
      { name: 'grep', desc: '搜索纯文本或正则表达式，支持上下文、文件过滤和命中统计', readOnly: true },
      { name: 'write', desc: '创建或整体覆盖文件，工作区外写入需确认' },
      { name: 'edit', desc: '按原文精确替换，支持同文件批量编辑，工作区外修改需确认' },
      { name: 'show_files', desc: '展示交付文件，支持预览、打开、另存和定位', readOnly: true },
    ],
  },
  {
    title: '命令与后台任务', icon: ToolIcon,
    tools: [
      { name: shellToolName(), desc: '执行命令，可在后台运行。极危命令由本地黑名单拒绝，其余不再逐次确认', alwaysAuto: true },
      { name: 'background', desc: '读取输出、等待或终止后台任务，仅终止任务需要确认' },
    ],
  },
  {
    title: '记忆与技能', icon: SparkIcon,
    tools: [
      { name: 'memory', desc: '读写工作区或全局的长期记忆' },
      { name: 'use_skill', desc: '加载技能正文', readOnly: true },
    ],
  },
  {
    title: '网页与图片', icon: ImageIcon,
    tools: [
      { name: 'web_fetch', desc: '抓取网页并转为 Markdown，必要时用浏览器渲染', readOnly: true },
      { name: 'view_image', desc: '查看图片内容，当前模型不支持图片时由读图模型代看', readOnly: true },
    ],
    includeOcr: true,
  },
]);

/* ---- 外观选项 ---- */
const UI_FONT_OPTIONS = [12, 13, 14, 15, 16];
const BUBBLE_FONT_OPTIONS = [13, 14, 15, 16, 17, 18, 20];
const HISTORY_OPTIONS: { v: number; label: string }[] = [
  { v: 0, label: '不限制' },
  { v: 50, label: '最近 50 条' },
  { v: 100, label: '最近 100 条' },
  { v: 200, label: '最近 200 条' },
  { v: 500, label: '最近 500 条' },
];

/* ---------- 状态 ---------- */
const draft = ref<Settings>(props.initial);
/** 手机访问链接(首选在前)与防火墙提示 */
const mobileWebURLs = ref<string[]>([]);
const mobileWebWarning = ref('');
function applyMobileWebStatus(st: MobileWebStatus) {
  mobileWebURLs.value = st.urls ?? [];
  mobileWebWarning.value = st.warning ?? '';
}
/** 打开设置时就回显已有链接(服务没关过就重启程序,口令与链接照旧) */
if (props.initial.mobileWebEnabled) {
  props.onMobileWebStatus().then(applyMobileWebStatus).catch(() => {});
}

async function toggleMobileWeb() {
  const enabled = !draft.value.mobileWebEnabled;
  try {
    const st = await props.onToggleMobileWeb(enabled);
    /* 开启时后端已生成新口令:这里一次性把开关与口令写回草稿并落盘
     * (拆成两次 set 会让「已开启 + 旧口令」短暂落盘) */
    const link = enabled ? st.urls[0] || '' : '';
    const token = link ? new URL(link).searchParams.get('token') || '' : '';
    const next = { ...draft.value, mobileWebEnabled: enabled, mobileWebToken: token };
    draft.value = next;
    await saveNow(next);
    applyMobileWebStatus(enabled ? st : { urls: [], warning: '' });
  } catch (e) { showToast(errText(e), false); }
}

async function retryMobileWebFirewall() {
  try {
    applyMobileWebStatus(await props.onRetryMobileWebFirewall());
    showToast(mobileWebWarning.value ? '防火墙仍未放行' : '已放行防火墙', !mobileWebWarning.value);
  } catch (e) { showToast(errText(e), false); }
}

async function copyMobileWebURL(index = 0) {
  const link = mobileWebURLs.value[index];
  if (!link) return;
  try {
    await copyText(link);
    showToast('已复制手机访问链接', true);
  } catch (e) { showToast(`复制失败:${errText(e)}`, false); }
}

/** 滑杆回显值:夹在 0~满档之间,旧数据超档时滑杆与读数都不跑偏 */
const collabMaxClamped = computed(() => {
  const n = Math.floor(Number(draft.value.collabMaxAgents) || 0);
  return Math.min(COLLAB_MAX_AGENTS_CEILING, Math.max(0, n));
});

/* ---------- 落盘:输入类字段去抖,离散控件立即(共用一条串行通道) ----------
 * 每次 props.onSave 都要让 Go 走一遍完整 SaveConfig:2 次 DPAPI(设置里含密钥)+
 * MarshalIndent + 2 次 fsync 的原子写 + `.bak` 轮转。文本输入与滑块是**逐字符/逐像素**
 * 事件 —— 粘贴一段 30 字符的密钥就是 30 次落盘、60 次 fsync,`.bak` 也退化成
 * 「上一个字符的版本」。所以输入类字段(见 setInput)改成去抖,并在
 * **切页 / 关弹窗 / 卸载**时立刻 flush,保证最后一次编辑一定落盘(不会「停手后没保存」)。
 *
 * 所有写点共用一条通道:props.onSave 会 await 后端,两次并发调用可能乱序覆盖
 * (先发起的后返回 → 旧设置盖掉新设置)。所以同一时刻只跑一次写,期间来的新值只留
 * 最新一份,等当前这次写完后接着写它。 */
const SAVE_DEBOUNCE_MS = 350;
/** 待落盘的最新设置(去抖窗口内只保留最后一次编辑) */
let pendingSave: Settings | null = null;
let saveTimer: number | null = null;
/** 正在进行中的写盘任务(串行:同一时刻只有一条) */
let saveTask: Promise<void> | null = null;

/** 把待落盘的设置写完(返回的 Promise 在「队列写空」时才 resolve,
 *  所以 await 它之后紧接着让后端按新设置动作(如 MCP 重连)是安全的) */
const drainSave = (): Promise<void> => {
  if (saveTask) return saveTask;
  if (!pendingSave) return Promise.resolve();
  saveTask = (async () => {
    try {
      while (pendingSave) {
        const data = pendingSave;
        pendingSave = null;
        await props.onSave(data);
      }
    } finally {
      saveTask = null;
    }
  })();
  return saveTask;
};

/** 立刻 flush 掉去抖窗口里还没落盘的修改(切页 / 关弹窗 / 卸载) */
const flushSave = async (): Promise<void> => {
  if (saveTimer !== null) {
    window.clearTimeout(saveTimer);
    saveTimer = null;
  }
  await drainSave();
};

/** 去抖落盘:输入类字段(文本逐键输入、滑块拖动)走这里 */
const queueSave = (data: Settings): void => {
  pendingSave = data;
  if (saveTimer !== null) window.clearTimeout(saveTimer);
  saveTimer = window.setTimeout(() => {
    saveTimer = null;
    void drainSave();
  }, SAVE_DEBOUNCE_MS);
};

/** 立即落盘:下拉/开关/按钮这类「一次交互」的修改。仍走同一条串行通道,
 *  不会与去抖窗口里的那一笔互相覆盖 */
const saveNow = async (data: Settings): Promise<void> => {
  pendingSave = data;
  await flushSave();
};

/** 更新草稿并立即持久化(设置项变更即生效,无需保存按钮) */
const set = <K extends keyof Settings>(k: K, v: Settings[K]) => {
  const next = { ...draft.value, [k]: v };
  draft.value = next;
  void saveNow(next);
};

/** 输入类字段:更新草稿 + 去抖落盘(文本逐键输入、滑块拖动;落盘时机见上方注释) */
const setInput = <K extends keyof Settings>(k: K, v: Settings[K]) => {
  const next = { ...draft.value, [k]: v };
  draft.value = next;
  queueSave(next);
};

/** 当前标签页:标签页之间互斥显示(不再是一页内锚点滚动) */
const activeTab = ref<SetTabKey>('basic');
/** 已挂载的标签页:首次激活才渲染正文,之后保留 DOM —— 打开设置时不必一次性渲染
 * 全部表单,同时保住各页的局部状态(模型添加行、技能目录输入、提示词编辑中的草稿) */
const loadedTabs = ref<Record<string, boolean>>({ basic: true });
/** 内容区滚动容器(各页共用,切页时归零) */
const contentEl = ref<HTMLElement | null>(null);

/** 切换标签页:首次进入才挂载该页,并把共用的滚动容器回到顶部 */
const selectTab = (key: SetTabKey) => {
  if (activeTab.value === key) return;
  /* 切页即 flush:去抖窗口里没落盘的输入不留到切页之后再写(它在原页已经改完了) */
  void flushSave();
  activeTab.value = key;
  loadedTabs.value[key] = true;
  /* 切到 MCP/SKILLS 页时补一次技能扫描:定时比对已不再无条件扫盘(见 useSettingsScan
   * 的 skillsActive),不留「技能页打开着却看到旧列表」 */
  if (key === 'mcpskills') void scan.scanSkillsQuiet();
  void nextTick(() => {
    if (contentEl.value) contentEl.value.scrollTop = 0;
  });
};

const showKey = ref(false);
const showSearchKey = ref(false);
const fetching = ref(false);
/* 可添加的模型候选(API /models 拉取结果,null = 尚未拉取) */
const candidates = ref<string[] | null>(null);
const fetchError = ref<string | null>(null);
/* ---- 添加模型:展开态 + 可输入下拉 ---- */
const addingModel = ref(false);
const modelNameInput = ref('');
const modelComboOpen = ref(false);
const modelNameRef = ref<HTMLInputElement | null>(null);
/* 轻量浮层提示(测试连接等一次性反馈,自动消失;不使用全局 Toast 以免被设置弹窗遮挡) */
const setToast = ref<{ text: string; ok: boolean | null } | null>(null);
let setToastTimer: number | null = null;

const showToast = (text: string, ok: boolean | null = null) => {
  setToast.value = { text, ok };
  if (setToastTimer !== null) window.clearTimeout(setToastTimer);
  setToastTimer = window.setTimeout(() => {
    setToast.value = null;
    setToastTimer = null;
  }, 3200);
};
const testing = ref(false);

/* MCP 状态与技能列表由 composables/useSettingsScan 持有(getter 注入避免 props 循环依赖) */
const scan = useSettingsScan({
  onRefreshMCP: () => props.onRefreshMCP(),
  onListSkills: () => props.onListSkills(),
  onDefaultSkillDir: () => props.onDefaultSkillDir(),
  skillsActive: () => activeTab.value === 'mcpskills',
});
const { mcpStatus, mcpError, skills, defaultSkillDir, skillError, startAutoScan, stopAutoScan } = scan;

/* OCR 工具状态(默认关闭;启用后按需下载推理引擎与模型,下载中轮询进度) */
const ocrStatus = ref<OCRStatus | null>(null);
let ocrPollTimer: number | null = null;

const refreshOcrStatus = async (): Promise<void> => {
  const app = window.go?.main?.App;
  if (!app?.OCRStatus) return;
  try {
    ocrStatus.value = await app.OCRStatus();
  } catch {
    /* 状态查询失败不打断设置界面,下一次轮询再试 */
  }
};
const startOcrPoll = (): void => {
  if (ocrPollTimer !== null) return;
  void refreshOcrStatus();
  ocrPollTimer = window.setInterval(() => {
    if (ocrStatus.value?.downloading) void refreshOcrStatus();
  }, 500);
};
const stopOcrPoll = (): void => {
  if (ocrPollTimer !== null) {
    window.clearInterval(ocrPollTimer);
    ocrPollTimer = null;
  }
};
const startOcrDownload = async (): Promise<void> => {
  const app = window.go?.main?.App;
  if (!app?.OCRDownload) return;
  try {
    await app.OCRDownload();
  } catch (e) {
    /* 下载错误通过 OCRStatus.error 展示 */
    void e;
  }
  await refreshOcrStatus();
};
const toggleOcr = (on: boolean): void => {
  const next = { ...draft.value, ocrEnabled: on };
  draft.value = next;
  void saveNow(next);
  if (on) {
    void refreshOcrStatus().then(() => {
      if (!ocrStatus.value?.installed && !ocrStatus.value?.downloading) void startOcrDownload();
    });
  }
};

/* MCP 编辑表单 */
const mcpDraft = ref<MCPServerDraft>(emptyServerDraft());
const editingServer = ref<string | null>(null);
const mcpModalOpen = ref(false);

/* 技能:待添加的目录输入框 */
const newSkillDir = ref('');

/* 系统已安装字体(后端 ListSystemFonts 获取;为空时仅显示「跟随系统」) */
const sysFonts = ref<string[]>([]);

/* 打开时同步草稿(仅打开瞬间,不跟随外部 initial 变化,避免保存循环重置输入)。
 * immediate:组件由外层 v-if 控制、仅在打开时创建,创建瞬间即执行重置。 */
watch(
  () => props.open,
  (open) => {
    if (!open) {
      /* 关弹窗:先把手头还没落盘的修改(去抖窗口里的输入)立刻写掉,再停掉后台扫描 */
      void flushSave();
      stopAutoScan();
      stopOcrPoll();
      return;
    }
    /* 浅拷贝 initial:后续所有修改均走不可变更新(见 set/各 toggle),不可原地改嵌套数组 */
    draft.value = { ...props.initial };
    /* 打开时回到第一页(上次停留的标签页与滚动位置不保留):只挂载「基本」,其余首次点开才渲染 */
    activeTab.value = 'basic';
    loadedTabs.value = { basic: true };
    showKey.value = false;
    candidates.value = null;
    fetchError.value = null;
    addingModel.value = false;
    modelNameInput.value = '';
    modelComboOpen.value = false;
    mcpStatus.value = null;
    mcpDraft.value = emptyServerDraft();
    editingServer.value = null;
    mcpError.value = null;
    skills.value = [];
    skillError.value = null;
    setToast.value = null;
    /* 打开时拉取系统字体列表 */
    sysFonts.value = [];
    window.go?.main?.App?.ListSystemFonts?.()
      .then((list) => {
        sysFonts.value = Array.isArray(list) ? list : [];
      })
      .catch(() => {
        sysFonts.value = [];
      });
    /* 打开即自动扫描(重连/校验 MCP + 重扫技能),之后定时静默比对,有变化才刷新界面 */
    startAutoScan();
    startOcrPoll();
  },
  { immediate: true }
);

/* Esc 关闭:优先关闭 MCP 编辑子弹窗(若打开),否则关闭整个设置面板 */
watch(
  () => props.open,
  (open) => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (mcpModalOpen.value) {
        mcpModalOpen.value = false;
        return;
      }
      props.onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  },
  { immediate: true }
);

/* 卸载时清理浮层定时器与自动扫描;顺手把去抖窗口里还没落盘的修改立刻写掉
 * (设置弹窗由外层 v-if 控制,关闭即卸载 —— 这是「最后一次编辑一定保存」的兜底) */
onBeforeUnmount(() => {
  if (setToastTimer !== null) window.clearTimeout(setToastTimer);
  stopAutoScan();
  stopOcrPoll();
  void flushSave();
});

/** 打开性能日志目录(%AppData%\\Felix\\logs):卡顿发生后直接翻 perf-*.jsonl */
const openPerfLogDir = async () => {
  const app = window.go?.main?.App;
  if (!app?.PerfLogDir) return;
  const dir = await app.PerfLogDir().catch(() => '');
  if (dir) await app.OpenExternal(dir).catch(() => undefined);
};

/* ================= 模型 tab ================= */

/** 读某模型的上下文配置(未设置返回 0) */
const ctxOf = (m: string): { input: number; output: number } => {
  const mc = (draft.value.modelContexts || {})[m];
  return { input: mc?.input || 0, output: mc?.output || 0 };
};

/* ---- 模型编辑弹层(表格只读,编辑/删除走操作列) ---- */
const modelEditOpen = ref(false);
/** 正在编辑的模型名(保存时据此定位原条目并改名) */
const modelEditName = ref('');
const modelEditDraft = ref({
  name: '',
  input: '',
  output: '',
  vision: false,
});
const modelEditErr = ref<string | null>(null);

/** 打开编辑弹层:用当前模型配置回填草稿(输入/输出按原始数字回填,便于二次编辑) */
const openEditModel = (m: string) => {
  const c = ctxOf(m);
  modelEditName.value = m;
  modelEditDraft.value = {
    name: m,
    input: c.input > 0 ? String(c.input) : '',
    output: c.output > 0 ? String(c.output) : '',
    vision: draft.value.visionModels.includes(m),
  };
  modelEditErr.value = null;
  modelEditOpen.value = true;
};

const closeEditModel = () => {
  modelEditOpen.value = false;
  modelEditName.value = '';
  modelEditErr.value = null;
};

/**
 * 保存模型编辑:名称(含引用同步)/输入上下文/输出上限/图片输入。
 *
 * 校验失败时留在弹层并给出行内提示(不再像内联输入那样把非法值静默清零);
 * 名称改动时同步默认模型、标题模型、图片标记与上下文配置的键。
 */
const saveModelEdit = () => {
  const origin = modelEditName.value;
  const name = modelEditDraft.value.name.trim();
  if (!origin) return;
  if (!name) {
    modelEditErr.value = '模型名称不能为空';
    return;
  }
  if (name !== origin && draft.value.models.includes(name)) {
    modelEditErr.value = `模型「${name}」已在列表中`;
    return;
  }
  const rawIn = modelEditDraft.value.input.trim();
  const rawOut = modelEditDraft.value.output.trim();
  const input = parseTokenCount(rawIn);
  const output = parseTokenCount(rawOut);
  if (rawIn && !input) {
    modelEditErr.value = '输入上下文无法识别:可填 128k、1m 或具体 token 数';
    return;
  }
  if (rawOut && !output) {
    modelEditErr.value = '输出上限无法识别:可填 128k、1m 或具体 token 数';
    return;
  }
  if (input > 0 && input < 1024) {
    modelEditErr.value = '输入上下文至少 1024 tokens(留空 = 按内置表自动匹配)';
    return;
  }
  const models = draft.value.models.map((x) => (x === origin ? name : x));
  const visionModels = draft.value.visionModels.filter((x) => x !== origin);
  if (modelEditDraft.value.vision) visionModels.push(name);
  const map: ModelContexts = { ...(draft.value.modelContexts || {}) };
  delete map[origin];
  if (input || output) map[name] = { input, output };
  let next: Settings = { ...draft.value, models, visionModels, modelContexts: map };
  if (draft.value.defaultModel === origin) next = { ...next, defaultModel: name };
  if (draft.value.titleModel === origin) next = { ...next, titleModel: name };
  /* 读图模型跟随改名;取消图片标记则清空(它必须真能看图) */
  let helper = draft.value.visionHelperModel;
  if (helper === origin) helper = modelEditDraft.value.vision ? name : '';
  if (helper && !visionModels.includes(helper)) helper = '';
  next = { ...next, visionHelperModel: helper };
  /* 压缩模型跟随改名;改名后不在模型列表里就清空(后端也会拒绝不存在的模型) */
  let compact = draft.value.compactModel;
  if (compact === origin) compact = name;
  if (compact && !models.includes(compact)) compact = '';
  next = { ...next, compactModel: compact };
  let verifier = draft.value.loopModel;
  if (verifier === origin) verifier = name;
  if (verifier && !models.includes(verifier)) verifier = '';
  next = { ...next, loopModel: verifier };
  /* 协同 agent 模型跟随改名;改名后不在模型列表里就清空(后端也会拒绝不存在的模型) */
  let collab = draft.value.collabModel;
  if (collab === origin) collab = name;
  if (collab && !models.includes(collab)) collab = '';
  next = { ...next, collabModel: collab };
  draft.value = next;
  void saveNow(next);
  closeEditModel();
};

/** 表格里展示的输入上下文:已设置 → 具体值,未设置 → 「自动」 */
const modelCtxLabel = (m: string): string => {
  const v = ctxOf(m).input;
  return v > 0 ? fmtTokens(v) : '自动';
};

/** 表格里展示的输出上限:未设置 → 「不限」 */
const outputLabel = (m: string): string => {
  const v = ctxOf(m).output;
  return v > 0 ? fmtTokens(v) : '不限';
};

/** 输入上下文的来源提示(表格单元格 title) */
const modelCtxHint = (m: string): string => {
  const v = ctxOf(m).input;
  if (v > 0) return `已设置:${fmtTokens(v)} tokens(空 = 按内置表自动匹配)`;
  const auto = builtinContextLimit(m);
  return auto
    ? `未设置,按内置表自动匹配 ${fmtTokens(auto)} tokens;可输入 128k、1m 或具体数字`
    : '未设置,按默认 128K 估算;可输入 128k、1m 或具体数字';
};

const addModel = (m: string) => {
  const name = m.trim();
  if (!name || draft.value.models.includes(name)) return;
  const models = [...draft.value.models, name];
  let next: Settings = { ...draft.value, models };
  if (!draft.value.defaultModel) next = { ...next, defaultModel: name };
  /* 输入上下文按内置模型表自动带出(可再改);表内未收录则留空 */
  const auto = builtinContextLimit(name) ?? 0;
  if (auto > 0) {
    next = {
      ...next,
      modelContexts: { ...(next.modelContexts || {}), [name]: { input: auto, output: ctxOf(name).output } },
    };
  }
  draft.value = next;
  void saveNow(next);
};

const removeModel = (m: string) => {
  const models = draft.value.models.filter((x) => x !== m);
  const visionModels = draft.value.visionModels.filter((x) => x !== m);
  const modelContexts: ModelContexts = { ...(draft.value.modelContexts || {}) };
  delete modelContexts[m];
  let next: Settings = { ...draft.value, models, visionModels, modelContexts };
  if (draft.value.visionHelperModel === m) next = { ...next, visionHelperModel: '' };
  if (draft.value.compactModel === m) next = { ...next, compactModel: '' };
  if (draft.value.loopModel === m) next = { ...next, loopModel: '' };
  if (draft.value.collabModel === m) next = { ...next, collabModel: '' };
  if (draft.value.defaultModel === m) next = { ...next, defaultModel: models.length ? models[0] : '' };
  draft.value = next;
  void saveNow(next);
};

type ModelRole = 'default' | 'title' | 'visionHelper' | 'compact' | 'loop' | 'collab';
const selectModel = (role: ModelRole, model: string, level: ThinkingLevel) => {
  /* 协同 Agent 的「跟随当前对话」是模型与思考强度一起跟随:选空模型时思考强度一并清空
   * (其余角色空模型只表示回退模型,思考强度仍保留各自的值)。 */
  const next =
    role === 'collab' && !model
      ? { ...draft.value, collabModel: '', collabThinking: '' as const }
      : { ...draft.value, [`${role}Model`]: model, [`${role}Thinking`]: level };
  draft.value = next;
  void saveNow(next);
};
const loadModelCaps = async (name: string) => (await window.go?.main?.App?.ThinkingCaps?.(name)) ?? null;

/* ---- 添加模型:展开行 + 可输入下拉(点击/聚焦从 API 拉取 /models 候选) ---- */

/** 展开添加行并聚焦输入框 */
const openAddModel = () => {
  addingModel.value = true;
  modelNameInput.value = '';
  modelComboOpen.value = false;
  nextTick(() => modelNameRef.value?.focus());
};

const cancelAddModel = () => {
  addingModel.value = false;
  modelNameInput.value = '';
  modelComboOpen.value = false;
};

/** 展开候选下拉:首次展开时拉取一次 /models(失败可点重试) */
const openModelCombo = () => {
  modelComboOpen.value = true;
  if (candidates.value === null && !fetching.value) void fetchModels(false);
};

const pickModelName = (m: string) => {
  modelNameInput.value = m;
  modelComboOpen.value = false;
};

/** 待添加的模型名(去空白;已存在则不可添加) */
const canAddModel = computed(() => {
  const name = modelNameInput.value.trim();
  return !!name && !draft.value.models.includes(name);
});

/** 候选列表:按输入过滤,已添加的排在后面且置灰 */
const modelSuggestions = computed(() => {
  const q = modelNameInput.value.trim().toLowerCase();
  const list = candidates.value ?? [];
  const filtered = q ? list.filter((m) => m.toLowerCase().includes(q)) : list;
  const fresh = filtered.filter((m) => !draft.value.models.includes(m));
  const added = filtered.filter((m) => draft.value.models.includes(m));
  return [...fresh, ...added].slice(0, 200);
});

const confirmAddModel = () => {
  if (!canAddModel.value) return;
  addModel(modelNameInput.value);
  cancelAddModel();
};

const fetchModels = async (asTest = false) => {
  fetching.value = true;
  fetchError.value = null;
  if (asTest) testing.value = true;
  try {
    const list = await props.onFetchModels(draft.value.apiServer.trim(), draft.value.apiKey.trim());
    candidates.value = list;
    if (asTest) showToast(`连接成功 · ${list.length} 个模型`, true);
  } catch (e) {
    const msg = errText(e);
    fetchError.value = msg;
    candidates.value = null;
    if (asTest) showToast(`连接失败:${msg}`, false);
  } finally {
    fetching.value = false;
    testing.value = false;
  }
};

/* ================= MCP tab ================= */

const saveMCPServer = async () => {
  const rawName = mcpDraft.value.name.trim();
  // 名称非必填:留空自动生成(server 名将作为工具名前缀,仅允许字母/数字/下划线/连字符)
  let name = rawName;
  if (!name) {
    let n = 1;
    while (draft.value.mcpServers.some((s) => s.name === `mcp-server-${n}`)) n++;
    name = `mcp-server-${n}`;
  } else if (!/^[a-zA-Z0-9_-]+$/.test(name)) {
    mcpError.value = 'server 名称仅支持字母、数字、下划线、连字符(不能包含中文等字符),或留空自动生成';
    return;
  }
  const args = mcpDraft.value.args.split(',').map((s) => s.trim()).filter(Boolean);
  const server: MCPServer = {
    name,
    type: mcpDraft.value.type,
    enabled: true,
  };
  if (mcpDraft.value.type === 'stdio') {
    server.command = mcpDraft.value.command.trim();
    server.args = args;
    const env = parseKV(mcpDraft.value.env);
    if (Object.keys(env).length) server.env = env;
  } else {
    server.url = mcpDraft.value.url.trim();
    const headers = parseKV(mcpDraft.value.headers);
    if (Object.keys(headers).length) server.headers = headers;
  }
  if (mcpDraft.value.type === 'stdio' && !server.command) {
    mcpError.value = 'stdio server 需要可执行命令';
    return;
  }
  if (mcpDraft.value.type !== 'stdio' && !server.url) {
    mcpError.value = 'http/sse server 需要 URL';
    return;
  }
  const exists = draft.value.mcpServers.some((s) => s.name === name && name !== editingServer.value);
  if (exists) {
    mcpError.value = `server "${name}" 已存在`;
    return;
  }
  let servers: MCPServer[];
  if (editingServer.value) {
    servers = draft.value.mcpServers.map((s) => (s.name === editingServer.value ? server : s));
  } else {
    servers = [...draft.value.mcpServers, server];
  }
  const next = { ...draft.value, mcpServers: servers };
  draft.value = next;
  await saveNow(next);
  mcpDraft.value = emptyServerDraft();
  editingServer.value = null;
  mcpError.value = null;
  mcpModalOpen.value = false;
  /* 新增/编辑后立即按最新配置连接(工具随连接就绪) */
  await reconnectMCP();
};

const removeMCPServer = async (name: string) => {
  const next = { ...draft.value, mcpServers: draft.value.mcpServers.filter((s) => s.name !== name) };
  draft.value = next;
  await saveNow(next);
  /* 删除后重连:后端会摘掉该 server 的旧连接与工具 */
  await reconnectMCP();
};

/* MCP 配置刚变更后是否正在重连(用于行内提示与开关禁用) */
const mcpBusy = ref(false);

/**
 * 保存设置后立即让后端按最新配置重连 MCP。
 * 启用/停用、新增、删除都走这里:启停入口只有「MCP」分区一处,切换即生效,
 * 不再需要等定时扫描、也不需要到别处分区再启用一次。
 */
const reconnectMCP = async () => {
  mcpBusy.value = true;
  try {
    await scan.autoScan(true);
  } finally {
    mcpBusy.value = false;
  }
};

const toggleMCPServer = async (name: string, enabled: boolean) => {
  const next = { ...draft.value, mcpServers: draft.value.mcpServers.map((s) => (s.name === name ? { ...s, enabled } : s)) };
  draft.value = next;
  /* 先等落盘再重连:后端 RefreshMCP 读的是磁盘上的设置 */
  await saveNow(next);
  await reconnectMCP();
};

/* ---- 内置 MCP server:DeepSeek 网页搜索(进程内运行,不写入 mcpServers) ---- */

/** 内置 server 名(工具全名 mcp__deepseek__search,与 Go 端 builtinmcp.DeepSeekName 一致) */
const BUILTIN_SEARCH_NAME = 'deepseek';

const builtinSearchOn = computed(() => !draft.value.disableBuiltinSearch);
/**
 * MCP 状态列表的安全视图:Go 侧返回 nil / 结构异常时 mcpStatus 可能不是数组,
 * 此时 `.find/.some` 会抛错,而它被模板里的 computed 求值 —— 一旦抛错,整个设置
 * 弹窗的组件更新都会中断(DOM 与状态不再同步,表现为输入框打字/删除没反应)。
 * 所以统一从这里取列表。
 */
const mcpList = computed<MCPStatus[]>(() => (Array.isArray(mcpStatus.value) ? mcpStatus.value : []));
const builtinSearchStatus = computed<MCPStatus | null>(
  () => mcpList.value.find((x) => x.name === BUILTIN_SEARCH_NAME) || null,
);
const builtinStatusClass = computed(() => {
  if (!builtinSearchOn.value) return 'idle';
  const st = builtinSearchStatus.value;
  if (!st) return 'idle';
  return st.status === 'connected' ? 'ok' : st.status === 'error' ? 'err' : 'idle';
});
const builtinStatusText = computed(() => {
  if (!builtinSearchOn.value) return '已停用';
  const st = builtinSearchStatus.value;
  if (!st) return '未连接(保存后自动连接)';
  if (st.status === 'connected') return `已连接 · ${st.toolCount} 个工具`;
  if (st.status === 'error') return st.error || '连接失败';
  return '未连接';
});

/** 切换内置搜索:连接/断开由该开关驱动,需要立即重连 */
const toggleBuiltinSearch = async (on: boolean) => {
  const next = { ...draft.value, disableBuiltinSearch: !on };
  draft.value = next;
  await saveNow(next);
  await reconnectMCP();
};

/** 搜索密钥:只走 DeepSeek 官方接口(无需服务地址);每次工具调用时读取,改动即时生效(无需重连) */
const updateBuiltinSearchField = (value: string) => {
  const v = value.trim();
  if (draft.value.searchAPIKey === v) return;
  const next = { ...draft.value, searchAPIKey: v };
  draft.value = next;
  /* 去抖落盘:密钥输入框是输入类字段(连续改会连打十几次 SaveConfig);
   * 关弹窗/切页时 flush 会把最后一次改动写下去 */
  queueSave(next);
};

/* ---- 内置 MCP server:AI 绘图(进程内运行;没填密钥时后端不会接入该 server) ---- */

/** 内置绘图 server 名(工具全名 mcp__draw__draw,与 Go 端 builtinmcp.DrawName 一致) */
const BUILTIN_DRAW_NAME = 'draw';
const showDrawKey = ref(false);
/** 密钥非空 = 启用(绘图密钥就是开关,与 Go 端 mergeBuiltinServers 同口径) */
const builtinDrawOn = computed(() => !!draft.value.drawAPIKey.trim());
const builtinDrawStatus = computed<MCPStatus | null>(
  () => mcpList.value.find((x) => x.name === BUILTIN_DRAW_NAME) || null,
);
const builtinDrawStatusClass = computed(() => {
  if (!builtinDrawOn.value) return 'idle';
  const st = builtinDrawStatus.value;
  if (!st) return 'idle';
  return st.status === 'connected' ? 'ok' : st.status === 'error' ? 'err' : 'idle';
});
const builtinDrawStatusText = computed(() => {
  if (!builtinDrawOn.value) return '未配置密钥（填写后自动启用）';
  const st = builtinDrawStatus.value;
  if (!st) return '未连接（保存后自动连接）';
  if (st.status === 'connected') return `已连接 · ${st.toolCount} 个工具`;
  if (st.status === 'error') return st.error || '连接失败';
  return '未连接';
});

/** 绘图密钥 / 服务地址:一次交互改完才落盘;密钥变了要重连(它决定绘图 server 是否接入) */
const updateBuiltinDrawField = async (field: 'drawAPIKey' | 'drawBaseURL', value: string) => {
  const v = value.trim();
  if (draft.value[field] === v) return;
  const next = { ...draft.value, [field]: v };
  draft.value = next;
  await saveNow(next);
  if (field === 'drawAPIKey') await reconnectMCP();
};

const editMCPServer = (s: MCPServer) => {
  editingServer.value = s.name;
  mcpError.value = null;
  mcpModalOpen.value = true;
  mcpDraft.value = {
    name: s.name,
    type: s.type,
    command: s.command || '',
    args: (s.args || []).join(','),
    env: kvToText(s.env),
    url: s.url || '',
    headers: kvToText(s.headers),
  };
};

const openNewMCP = () => {
  editingServer.value = null;
  mcpDraft.value = emptyServerDraft();
  mcpError.value = null;
  mcpModalOpen.value = true;
};

/* ================= 技能 tab ================= */

const loadSkills = async () => {
  try {
    skills.value = await props.onListSkills();
    defaultSkillDir.value = await props.onDefaultSkillDir();
    skillError.value = null;
  } catch (e) {
    skillError.value = errText(e);
  }
};

const addSkillDir = async (dir: string) => {
  const d = dir.trim();
  if (!d) return;
  if (draft.value.skillDirs.includes(d)) return;
  const next = { ...draft.value, skillDirs: [...draft.value.skillDirs, d] };
  draft.value = next;
  void saveNow(next);
  newSkillDir.value = '';
  await loadSkills();
};

const removeSkillDir = async (d: string) => {
  const next = { ...draft.value, skillDirs: draft.value.skillDirs.filter((x) => x !== d) };
  draft.value = next;
  void saveNow(next);
  await loadSkills();
};

const browseSkillDir = async () => {
  const dir = await props.onBrowseFolder();
  if (dir) await addSkillDir(dir);
};

/** 技能启用/停用:写入 disabledSkills(Go 端只停掉索引注入与 use_skill 加载,技能列表照常显示该技能) */
const toggleSkill = (name: string, on: boolean) => {
  const disabled = on
    ? draft.value.disabledSkills.filter((x) => x !== name)
    : draft.value.disabledSkills.includes(name)
      ? draft.value.disabledSkills
      : [...draft.value.disabledSkills, name];
  const next = { ...draft.value, disabledSkills: disabled };
  draft.value = next;
  void saveNow(next);
};

/* ================= 工具 tab ================= */

const toggleTool = (name: string, on: boolean) => {
  const disabled = on
    ? draft.value.disabledTools.filter((x) => x !== name)
    : draft.value.disabledTools.includes(name)
      ? draft.value.disabledTools
      : [...draft.value.disabledTools, name];
  const next = { ...draft.value, disabledTools: disabled };
  draft.value = next;
  void saveNow(next);
};

/** 单工具权限覆盖(auto/ask;清除时回退全局) */
const setToolPerm = (name: string, v: 'auto' | 'ask') => {
  const perms = { ...draft.value.toolPermissions, [name]: v };
  const next = { ...draft.value, toolPermissions: perms };
  draft.value = next;
  void saveNow(next);
};

/* MCP 连接统计(服务器启停/连接的唯一入口是「MCP」分区) */
const connectedCount = computed(
  () =>
    draft.value.mcpServers.filter(
      (s) => s.enabled && mcpList.value.some((x) => x.name === s.name && x.status === 'connected')
    ).length
);

/* ================= 通知声音 ================= */

/** 当前所选声音风格的说明(显示在设置项副标题) */
const soundStyleHint = computed(
  () => SOUND_STYLES.find((s) => s.key === draft.value.notifySoundStyle)?.desc ?? '选择通知提示音的音色'
);

/** 试听当前选中的声音(播放「完成」提示音) */
const previewNotifySound = () => previewSound(draft.value.notifySoundStyle, draft.value.notifyVolume);

const sendHint = computed(
  () =>
    ({
      enter: '回车发送 · Ctrl+回车、Shift+回车 换行',
      ctrl: 'Ctrl+回车 发送 · 回车、Shift+回车 换行',
      shift: 'Shift+回车 发送 · 回车、Ctrl+回车 换行',
    })[draft.value.sendShortcut]
);

const shortcuts = computed(() => {
  const sc = draft.value.settingsShortcut;
  const custom = [sc.ctrl && 'Ctrl', sc.alt && 'Alt', sc.shift && 'Shift', sc.meta && 'Meta', sc.code.replace(/^(Key|Digit)/, '')];
  return [
    { label: '新建对话', keys: ['Ctrl', 'N'] },
    { label: '折叠或展开侧栏', keys: ['Ctrl', 'B'] },
    { label: '打开设置', keys: ['Ctrl', ','] },
    { label: '打开或关闭设置', keys: custom.filter(Boolean) },
    { label: '采集性能数据', keys: ['Ctrl', 'Alt', 'P'] },
  ];
});
</script>

<template>
  <div v-if="open" class="overlay" v-dismiss="onClose">
    <div class="dialog settings-dialog" @click.stop>
      <div class="settings-head">
        <span class="settings-title">
          <span class="mono">SETTINGS</span>设置
        </span>

        <!-- 分区导航:标签页(在标题栏内左对齐),点击切换正文,不再做锚点滚动 -->
        <div class="settings-tabs" role="tablist" aria-label="设置分区">
          <button
            v-for="t in SET_TABS"
            :key="t.key"
            role="tab"
            :aria-selected="activeTab === t.key"
            class="set-tab"
            :class="{ active: activeTab === t.key }"
            @click="selectTab(t.key)"
          >
            <component :is="t.icon" aria-hidden="true" />
            <span class="set-tab-label" :data-label="t.label">{{ t.label }}</span>
          </button>
        </div>

        <button class="icon-btn" aria-label="关闭设置" @click="onClose">
          <CloseIcon />
        </button>
      </div>

      <div class="settings-body">
        <!-- 一次性反馈浮层(测试连接结果等):浮在内容之上,数秒后自动消失 -->
        <div v-if="setToast" class="set-toast" :class="{ err: setToast.ok === false }" role="status">
          {{ setToast.text }}
        </div>

        <div ref="contentEl" class="settings-content">
          <div v-if="loadedTabs.basic" v-show="activeTab === 'basic'" class="settings-page">
            <SettingsGroup title="外观与字体" :icon="SunIcon">
              <div class="setting-row">
                <div class="setting-label">
                  主题<small>切换整个应用的配色</small>
                </div>
                <div class="setting-ctrl">
                  <div class="seg theme-options" role="radiogroup" aria-label="主题">
                    <button type="button" :class="{ on: draft.theme === 'dark' }" @click="set('theme', 'dark')"><MoonIcon />深色</button>
                    <button type="button" :class="{ on: draft.theme === 'light' }" @click="set('theme', 'light')"><SunIcon />浅色</button>
                  </div>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  界面字号<small>窗口、侧栏与设置界面</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    :value="draft.uiFontSize"
                    @change="set('uiFontSize', Number(($event.target as HTMLSelectElement).value))"
                    aria-label="界面字号"
                  >
                    <option v-for="n in UI_FONT_OPTIONS" :key="n" :value="n">
                      {{ `${n}px` }}
                    </option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  气泡字号<small>仅影响聊天气泡与历史列表</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    :value="draft.bubbleFontSize"
                    @change="set('bubbleFontSize', Number(($event.target as HTMLSelectElement).value))"
                    aria-label="气泡字号"
                  >
                    <option v-for="n in BUBBLE_FONT_OPTIONS" :key="n" :value="n">{{ n }}px</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  内容字体<small>气泡正文使用的字体</small>
                </div>
                <div class="setting-ctrl">
                  <FontPicker
                    :modelValue="draft.fontFamily"
                    :fonts="sysFonts"
                    :width="200"
                    @update:modelValue="set('fontFamily', $event)"
                  />
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="通知声音" :icon="BellIcon">
              <div class="setting-row">
                <div class="setting-label">
                  通知提示音<small>收到授权请求、表单提问或任务完成时播放提示音</small>
                </div>
                <div class="setting-ctrl">
                  <label class="switch" :title="draft.notifySound ? '点击关闭' : '点击开启'">
                    <input
                      type="checkbox"
                      :checked="draft.notifySound"
                      @change="set('notifySound', ($event.target as HTMLInputElement).checked)"
                      aria-label="通知提示音"
                    />
                    <span></span>
                  </label>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  声音风格<small>{{ soundStyleHint }}</small>
                </div>
                <div class="setting-ctrl sound-options">
                  <select
                    class="qs-input"
                    :value="draft.notifySoundStyle"
                    @change="set('notifySoundStyle', ($event.target as HTMLSelectElement).value as SoundStyle)"
                    aria-label="通知声音风格"
                  >
                    <option v-for="s in SOUND_STYLES" :key="s.key" :value="s.key">{{ s.label }}</option>
                  </select>
                  <button class="btn-outline" @click="previewNotifySound">试听</button>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  提示音响度<small>标准响度为 100%，可在 20% 到 150% 之间调整</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    type="range" min="20" max="150" step="5"
                    :value="Math.round(draft.notifyVolume)"
                    @input="setInput('notifyVolume', Number(($event.target as HTMLInputElement).value))"
                    aria-label="提示音响度"
                  />
                  <span class="slider-val">{{ Math.round(draft.notifyVolume) }}%</span>
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="常用快捷键" :icon="CodeIcon">
              <div v-for="item in shortcuts" :key="item.label" class="setting-row shortcut-row">
                <div class="setting-label">{{ item.label }}</div>
                <div class="setting-ctrl">
                  <template v-for="(key, i) in item.keys" :key="i">
                    <span v-if="i" class="hint">+</span>
                    <kbd class="kbd">{{ key }}</kbd>
                  </template>
                </div>
              </div>
            </SettingsGroup>
          </div>

          <div v-if="loadedTabs.chat" v-show="activeTab === 'chat'" class="settings-page">
            <SettingsGroup title="发送与回复" :icon="ChatBubbleIcon">
              <div class="setting-row">
                <div class="setting-label">
                  发送消息快捷键<small class="hint">{{ sendHint }}</small>
                </div>
                <div class="setting-ctrl">
                  <div class="seg" role="radiogroup" aria-label="发送消息快捷键">
                    <button type="button" :class="{ on: draft.sendShortcut === 'enter' }" @click="set('sendShortcut', 'enter')">回车</button>
                    <button type="button" :class="{ on: draft.sendShortcut === 'ctrl' }" @click="set('sendShortcut', 'ctrl')">Ctrl+回车</button>
                    <button type="button" :class="{ on: draft.sendShortcut === 'shift' }" @click="set('sendShortcut', 'shift')">Shift+回车</button>
                  </div>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  回复语言<small>在系统提示词中指定模型的回复语言</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    class="qs-input"
                    :value="draft.language ?? '中文'"
                    @input="setInput('language', ($event.target as HTMLInputElement).value.trim() || '中文')"
                    placeholder="中文"
                    aria-label="回复语言"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  平滑流式输出<small>逐字显示回复，关闭后按句或分批显示</small>
                </div>
                <div class="setting-ctrl">
                  <label class="switch" :title="draft.smoothStream ? '点击关闭' : '点击开启'">
                    <input
                      type="checkbox"
                      :checked="draft.smoothStream"
                      @change="set('smoothStream', ($event.target as HTMLInputElement).checked)"
                      aria-label="平滑流式输出"
                    />
                    <span></span>
                  </label>
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="启动与历史" :icon="RestoreIcon">
              <div class="setting-row">
                <div class="setting-label">
                  启动时打开<small>打开新对话或恢复上次的对话</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    :value="draft.startMode"
                    @change="set('startMode', ($event.target as HTMLSelectElement).value as 'new' | 'last')"
                    aria-label="启动时打开的对话"
                  >
                    <option value="new">打开新对话</option>
                    <option value="last">恢复上次的对话</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  历史保留<small>超出上限的旧对话会自动删除，无法恢复</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    :value="draft.historyLimit"
                    @change="set('historyLimit', Number(($event.target as HTMLSelectElement).value))"
                    aria-label="历史保留条数"
                  >
                    <option v-if="!HISTORY_OPTIONS.some((o) => o.v === draft.historyLimit)" :value="draft.historyLimit">
                      最近 {{ draft.historyLimit }} 条
                    </option>
                    <option v-for="o in HISTORY_OPTIONS" :key="o.v" :value="o.v">{{ o.label }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  保留空分组<small>删空项目对话后保留折叠的分组，悬停组头可移除</small>
                </div>
                <div class="setting-ctrl">
                  <label class="switch" :title="draft.keepEmptyGroups ? '点击关闭' : '点击开启'">
                    <input
                      type="checkbox"
                      :checked="draft.keepEmptyGroups"
                      @change="set('keepEmptyGroups', ($event.target as HTMLInputElement).checked)"
                      aria-label="保留空分组"
                    />
                    <span></span>
                  </label>
                </div>
              </div>
            </SettingsGroup>
          </div>

          <div v-if="loadedTabs.models" v-show="activeTab === 'models'" class="settings-page">
            <SettingsGroup title="服务连接" :icon="ForkIcon">
              <div class="setting-row">
                <div class="setting-label">
                  API 地址<small>兼容 OpenAI 格式的服务端点</small>
                </div>
                <div class="setting-ctrl wide">
                  <input
                    class="qs-input"
                    aria-label="API 地址"
                    placeholder="https://api.deepseek.com/v1"
                    :value="draft.apiServer"
                    @input="setInput('apiServer', ($event.target as HTMLInputElement).value)"
                    spellcheck="false"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  API 密钥<small>仅保存在本机，不随对话上传</small>
                </div>
                <div class="setting-ctrl wide">
                  <span class="pass-field" style="flex: 1; position: relative; display: flex; align-items: center; min-width: 0">
                    <input
                      class="qs-input"
                      style="flex: 1; min-width: 0; padding-right: 30px"
                      :type="showKey ? 'text' : 'password'"
                      aria-label="API 密钥"
                      placeholder="sk-…"
                      :value="draft.apiKey"
                      @input="setInput('apiKey', ($event.target as HTMLInputElement).value)"
                      spellcheck="false"
                    />
                    <button
                      class="icon-btn"
                      style="position: absolute; right: 2px; width: 26px; height: 26px"
                      :title="showKey ? '隐藏密钥' : '显示密钥'"
                      :aria-label="showKey ? '隐藏密钥' : '显示密钥'"
                      @click="showKey = !showKey"
                    >
                      <EyeOffIcon v-if="showKey" />
                      <EyeIcon v-else />
                    </button>
                  </span>
                  <button
                    class="btn-outline"
                    :disabled="testing || !draft.apiServer.trim() || !draft.apiKey.trim()"
                    @click="() => void fetchModels(true)"
                  >
                    {{ testing ? '测试中…' : '测试连接' }}
                  </button>
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="模型列表" :icon="ListBoxIcon">
              <template #actions>
                <button
                  v-if="!addingModel"
                  class="btn-outline"
                  title="添加模型(可从 API 的 /models 列表中选择,也可自行输入)"
                  @click="openAddModel"
                >
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.09" stroke-linecap="round" width="14" height="14"><path d="M12 5v14M5 12h14" /></svg>
                  添加模型
                </button>
              </template>
              <!-- 添加模型:模型名是可输入下拉(点击时从 API 拉取 /models 候选) -->
              <div v-if="addingModel" class="model-add-row">
                <div class="mm-combo">
                  <input
                    ref="modelNameRef"
                    class="qs-input mm-combo-input"
                    placeholder="输入模型 ID,或点击展开 API 模型列表"
                    v-model="modelNameInput"
                    spellcheck="false"
                    @focus="openModelCombo"
                    @click="openModelCombo"
                    @input="modelComboOpen = true"
                    @keydown.enter.prevent="confirmAddModel"
                    @keydown.esc.prevent="modelComboOpen = false"
                  />
                  <button
                    class="mm-combo-btn"
                    :class="{ open: modelComboOpen }"
                    :aria-expanded="modelComboOpen"
                    aria-label="展开可用模型列表"
                    @click="modelComboOpen ? (modelComboOpen = false) : openModelCombo()"
                  >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
                      <path d="m6 9 6 6 6-6" />
                    </svg>
                  </button>
                  <div v-if="modelComboOpen" class="mm-combo-mask" v-dismiss="() => (modelComboOpen = false)"></div>
                  <div v-if="modelComboOpen" class="mm-combo-menu" role="listbox">
                    <div v-if="fetching" class="mm-combo-tip">正在从 {{ draft.apiServer.trim() || 'API 地址' }}/models 拉取模型…</div>
                    <div v-else-if="fetchError" class="mm-combo-tip err">
                      <span>{{ fetchError }}</span>
                      <button class="mm-combo-retry" @click="() => void fetchModels(false)">重试</button>
                    </div>
                    <div v-else-if="modelSuggestions.length === 0" class="mm-combo-tip">
                      {{ (candidates?.length ?? 0) === 0 ? 'API 未返回模型,可直接输入 ID' : '没有匹配的模型,可直接输入 ID' }}
                    </div>
                    <button
                      v-for="m in modelSuggestions"
                      :key="m"
                      type="button"
                      class="mm-combo-item"
                      :class="{ added: draft.models.includes(m) }"
                      :disabled="draft.models.includes(m)"
                      role="option"
                      :aria-selected="m === modelNameInput"
                      @mousedown.prevent
                      @click="pickModelName(m)"
                    >
                      <span class="mm-combo-name">{{ m }}</span>
                      <span v-if="draft.models.includes(m)" class="mm-combo-mark">已添加</span>
                    </button>
                  </div>
                </div>
                <button class="btn-solid" :disabled="!canAddModel" @click="confirmAddModel">添加</button>
                <button class="btn-outline" @click="cancelAddModel">取消</button>
              </div>

              <div v-if="draft.models.length === 0 && !addingModel" class="mcp-empty">暂无模型，点击右上角「添加模型」</div>
              <div v-else class="model-table">
                <div class="model-thead">
                  <span class="mt-col-name">模型名称</span>
                  <span class="mt-col-num">输入上下文</span>
                  <span class="mt-col-num">输出上限</span>
                  <span class="mt-col-vision">图片</span>
                  <span class="mt-col-ops">操作</span>
                </div>
                <div
                  v-for="m in draft.models"
                  :key="m"
                  class="model-tr"
                  :class="{ on: m === draft.defaultModel }"
                >
                  <span class="mt-col-name" :title="m">
                    {{ m }}
                    <span v-if="m === draft.defaultModel" class="mt-default-tag">默认</span>
                  </span>
                  <span class="mt-col-num mt-val" :title="modelCtxHint(m)">{{ modelCtxLabel(m) }}</span>
                  <span class="mt-col-num mt-val" title="输出 token 上限;未设置 = 不限制(请求不注入 max_tokens)">{{ outputLabel(m) }}</span>
                  <span
                    class="mt-col-vision mt-val"
                    :title="draft.visionModels.includes(m) ? '已标记:该模型支持图片输入' : '未标记:该模型不支持图片输入'"
                  >{{ draft.visionModels.includes(m) ? '✓' : '—' }}</span>
                  <span class="mt-col-ops">
                    <button
                      class="icon-btn mt-btn"
                      :title="`编辑模型 ${m}`"
                      :aria-label="`编辑模型 ${m}`"
                      @click="openEditModel(m)"
                    >
                      <EditIcon />
                    </button>
                    <button
                      class="icon-btn mt-btn mt-del"
                      :title="`删除模型 ${m}`"
                      :aria-label="`删除模型 ${m}`"
                      @click="removeModel(m)"
                    >
                      <XSmallIcon />
                    </button>
                  </span>
                </div>
              </div>
              <div v-if="draft.models.length" class="hint mt-1.5">
                点击编辑图标可修改模型名称、输入上下文、输出上限和图片支持
              </div>
            </SettingsGroup>
            <SettingsGroup title="对话与辅助模型" :icon="BotIcon">
              <div class="setting-row">
                <div class="setting-label">
                  默认对话模型<small>新会话使用的模型</small>
                </div>
                <div class="setting-ctrl">
                  <ModelPicker
                    setting-label="默认对话模型"
                    :model="draft.defaultModel"
                    :model-options="draft.models"
                    :thinking="draft.defaultThinking || 'off'"
                    :on-load-caps="loadModelCaps"
                    :on-select="(model, level) => selectModel('default', model, level)"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  标题生成模型<small>生成对话标题和摘要，建议选择低成本模型</small>
                </div>
                <div class="setting-ctrl">
                  <ModelPicker
                    setting-label="标题生成模型"
                    empty-label="不生成，截取对话文本"
                    :model="draft.titleModel"
                    :model-options="draft.models"
                    :thinking="draft.titleThinking || 'off'"
                    :inherited-thinking="draft.titleThinking ? undefined : '默认'"
                    :on-load-caps="loadModelCaps"
                    :on-select="(model, level) => selectModel('title', model, level)"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  读图模型<small>当前模型无法读图时使用，仅列出支持图片输入的模型</small>
                </div>
                <div class="setting-ctrl">
                  <ModelPicker
                    setting-label="读图模型"
                    empty-label="未配置读图模型"
                    :model="draft.visionHelperModel"
                    :model-options="draft.visionModels"
                    :thinking="draft.visionHelperThinking || 'off'"
                    :inherited-thinking="draft.visionHelperThinking ? undefined : '默认'"
                    :on-load-caps="loadModelCaps"
                    :on-select="(model, level) => selectModel('visionHelper', model, level)"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  协同 Agent 模型<small>协同 agent 使用的模型与思考强度；不选则跟随当前对话的模型与思考强度</small>
                </div>
                <div class="setting-ctrl">
                  <ModelPicker
                    setting-label="协同 Agent 模型"
                    empty-label="跟随当前对话"
                    :model="draft.collabModel"
                    :model-options="draft.models"
                    :thinking="draft.collabThinking || 'off'"
                    :inherited-thinking="draft.collabThinking ? undefined : '跟随主对话'"
                    :on-load-caps="loadModelCaps"
                    :on-select="(model, level) => selectModel('collab', model, level)"
                  />
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="上下文压缩" :icon="CompressIcon">
              <div class="setting-row">
                <div class="setting-label">
                  压缩模型<small>所选模型的上下文窗口小于对话模型时，自动使用对话模型</small>
                </div>
                <div class="setting-ctrl">
                  <ModelPicker
                    setting-label="压缩模型"
                    empty-label="跟随当前对话模型"
                    :model="draft.compactModel"
                    :model-options="draft.models"
                    :thinking="draft.compactThinking || 'off'"
                    :on-load-caps="loadModelCaps"
                    :on-select="(model, level) => selectModel('compact', model, level)"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  压缩阈值<small>工具调用期间，上下文占用达到阈值时自动压缩旧消息</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    type="range" min="0" max="100"
                    :value="Math.round(draft.compressThreshold)"
                    @input="setInput('compressThreshold', Number(($event.target as HTMLInputElement).value))"
                    aria-label="压缩阈值"
                  />
                  <span class="slider-val">{{ Math.round(draft.compressThreshold) }}%</span>
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="Loop 验收" :icon="CheckIcon">
              <div class="setting-row">
                <div class="setting-label">
                  Loop 验收模型<small>独立检查成果，可运行命令、编写测试并调用 MCP，沿用对话工具权限。请选择支持工具调用的模型</small>
                </div>
                <div class="setting-ctrl">
                  <ModelPicker
                    setting-label="Loop 验收模型"
                    empty-label="跟随当前对话模型"
                    :model="draft.loopModel"
                    :model-options="draft.models"
                    :thinking="draft.loopThinking || 'off'"
                    :inherited-thinking="draft.loopThinking ? undefined : '跟随对话'"
                    :on-load-caps="loadModelCaps"
                    :on-select="(model, level) => selectModel('loop', model, level)"
                  />
                </div>
              </div>
            </SettingsGroup>
          </div>

          <div v-if="loadedTabs.tools" v-show="activeTab === 'tools'" class="settings-page">
            <SettingsGroup title="工具审批" :icon="CheckIcon">
              <div class="setting-row">
                <div class="setting-label">统一审批<small>设置默认授权方式，部分工具可在下方单独调整</small></div>
                <div class="seg" role="radiogroup" aria-label="统一审批模式">
                  <button type="button" title="询问:每次工具调用都先确认" :class="{ on: draft.permissionMode === 'ask' }" @click="set('permissionMode', 'ask')">询问</button>
                  <button type="button" title="自动:写操作在工作区内直接执行" :class="{ on: draft.permissionMode === 'auto' }" @click="set('permissionMode', 'auto')">自动</button>
                  <button type="button" :class="{ on: draft.permissionMode === 'yolo' }" @click="set('permissionMode', 'yolo')">YOLO</button>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">自动批准模式<small>新对话默认开启输入区的「自动批准」，不影响已有对话</small></div>
                <label class="switch" :title="draft.autoApproveDefault ? '点击关闭' : '点击开启'">
                  <input
                    type="checkbox"
                    :checked="draft.autoApproveDefault"
                    @change="set('autoApproveDefault', ($event.target as HTMLInputElement).checked)"
                    aria-label="自动批准模式"
                  />
                  <span></span>
                </label>
              </div>
            </SettingsGroup>
            <SettingsGroup title="协同 Agent" :icon="ForkIcon">
              <div class="setting-row">
                <div class="setting-label">
                  最大协同 Agent 数<small>含出错待重试的 Agent。每个对话默认 5 个，设为 0 关闭派单</small>
                </div>
                <div class="setting-ctrl">
                  <div class="slider-scale">
                    <input
                      type="range"
                      min="0"
                      :max="COLLAB_MAX_AGENTS_CEILING"
                      step="1"
                      :value="collabMaxClamped"
                      :aria-valuetext="collabMaxClamped === 0 ? '关闭' : `${collabMaxClamped} 个`"
                      aria-label="最大协同 agent 数"
                      @input="setInput('collabMaxAgents', Number(($event.target as HTMLInputElement).value))"
                    />
                    <div class="slider-ticks" aria-hidden="true">
                      <span
                        v-for="n in COLLAB_MAX_AGENT_TICKS"
                        :key="n"
                        :style="{ left: `calc(9px + ${n / COLLAB_MAX_AGENTS_CEILING} * (100% - 18px))` }"
                        :class="{ on: n <= collabMaxClamped }"
                      >{{ n === 0 ? '关闭' : n }}</span>
                    </div>
                  </div>
                  <span class="slider-val slider-val-wide">{{ collabMaxClamped === 0 ? '关闭' : `${collabMaxClamped} 个` }}</span>
                </div>
              </div>
            </SettingsGroup>
            <SettingsGroup v-for="group in toolGroups" :key="group.title" :title="group.title" :icon="group.icon">
              <div v-for="t in group.tools" :key="t.name" class="tool-row">
                <div class="tool-main">
                  <span class="tool-label">
                    {{ toolLabel(t.name) }}
                    <code v-if="toolLabel(t.name) !== t.name">{{ t.name }}</code>
                  </span>
                  <span class="tool-desc">{{ t.desc }}</span>
                </div>
                <select
                  class="qs-input perm"
                  :value="t.alwaysAuto ? 'auto' : t.alwaysAsk ? 'ask' : draft.toolPermissions[t.name] || 'auto'"
                  :disabled="!!t.readOnly || !!t.alwaysAsk || !!t.alwaysAuto"
                  :title="t.readOnly ? '只读工具默认放行' : t.alwaysAuto ? '该工具不再逐次确认(极危命令由本地黑名单直接拒绝),此设置不生效' : t.alwaysAsk ? 'yolo 下低危命令放行,高危命令仍需确认;其余模式一律确认' : '自动允许 / 询问'"
                  :aria-label="`${t.name} 权限`"
                  @change="setToolPerm(t.name, ($event.target as HTMLSelectElement).value as 'auto' | 'ask')"
                >
                  <option value="auto">自动允许</option>
                  <option value="ask">询问</option>
                </select>
                <label class="switch" :title="!draft.disabledTools.includes(t.name) ? '点击停用' : '点击启用'">
                  <input type="checkbox" :checked="!draft.disabledTools.includes(t.name)" @change="toggleTool(t.name, ($event.target as HTMLInputElement).checked)" :aria-label="`启用 ${t.name}`" />
                  <span></span>
                </label>
              </div>
              <!-- OCR 工具:默认关闭;启用需下载推理引擎与模型(软件默认不打包) -->
              <div v-if="group.includeOcr" class="tool-row">
                <div class="tool-main">
                  <span class="tool-label">
                    {{ toolLabel('ocr') }}
                    <code v-if="toolLabel('ocr') !== 'ocr'">ocr</code>
                    <span class="group-tag builtin">默认关闭</span>
                  </span>
                  <span class="tool-desc">识别图片文字并返回文本与坐标，首次使用需下载引擎与模型</span>
                  <span v-if="ocrStatus?.downloading" class="tool-desc">正在下载 OCR 引擎与模型… {{ Math.round(ocrStatus.progress || 0) }}%</span>
                  <span v-else-if="ocrStatus?.error" class="tool-desc" style="color: var(--error)">{{ ocrStatus.error }}</span>
                  <span v-else-if="ocrStatus?.installed" class="tool-desc">推理引擎与模型已就绪</span>
                </div>
                <button
                  type="button"
                  class="btn-outline small"
                  :disabled="ocrStatus?.downloading"
                  @click="startOcrDownload"
                >
                  {{ ocrStatus?.downloading ? '下载中…' : ocrStatus?.installed ? '重新下载' : '下载引擎与模型' }}
                </button>
                <label class="switch" :title="draft.ocrEnabled ? '点击关闭 OCR 工具' : '点击启用 OCR 工具'">
                  <input type="checkbox" :checked="draft.ocrEnabled" @change="toggleOcr(($event.target as HTMLInputElement).checked)" aria-label="启用 ocr" />
                  <span></span>
                </label>
              </div>
            </SettingsGroup>
          </div>

          <div v-if="loadedTabs.mcpskills" v-show="activeTab === 'mcpskills'" class="settings-page">
            <div v-if="mcpError" class="hint text-error" role="alert">{{ mcpError }}</div>
            <SettingsGroup title="内置网页搜索" :icon="SearchIcon">
              <div class="mcp-builtin">
                <div class="mcp-row">
                  <span class="mcp-status" :class="builtinStatusClass" :title="builtinStatusText"></span>
                  <div class="mcp-main">
                    <span class="mcp-name">
                      DeepSeek 网页搜索
                      <span class="mcp-tag">内置</span>
                    </span>
                    <span class="mcp-sub">{{ builtinStatusText }}</span>
                  </div>
                  <span v-if="mcpBusy" class="mcp-busy" title="正在按最新设置连接…">
                    <span class="proc-spin"></span>
                  </span>
                  <div class="mcp-ops">
                    <label class="switch" :title="mcpBusy ? '正在连接…' : builtinSearchOn ? '点击停用' : '点击启用'">
                      <input
                        type="checkbox"
                        :checked="builtinSearchOn"
                        :disabled="mcpBusy"
                        aria-label="启用 DeepSeek 网页搜索"
                        @change="toggleBuiltinSearch(($event.target as HTMLInputElement).checked)"
                      />
                      <span></span>
                    </label>
                  </div>
                </div>
                <div v-if="builtinSearchOn" class="builtin-search">
                  <div class="builtin-search-row">
                    <label class="builtin-search-label" for="builtin-search-key">
                      搜索密钥
                      <small>使用 DeepSeek 官方服务，密钥仅保存在本机</small>
                    </label>
                    <div class="builtin-search-ctrl">
                      <span class="pass-field">
                        <input
                          id="builtin-search-key"
                          class="qs-input"
                          :type="showSearchKey ? 'text' : 'password'"
                          :value="draft.searchAPIKey"
                          placeholder="sk-…"
                          spellcheck="false"
                          autocomplete="off"
                          @change="updateBuiltinSearchField(($event.target as HTMLInputElement).value)"
                        />
                        <button
                          class="icon-btn"
                          :title="showSearchKey ? '隐藏密钥' : '显示密钥'"
                          :aria-label="showSearchKey ? '隐藏密钥' : '显示密钥'"
                          @click="showSearchKey = !showSearchKey"
                        >
                          <EyeOffIcon v-if="showSearchKey" />
                          <EyeIcon v-else />
                        </button>
                      </span>
                    </div>
                  </div>
                </div>
                <p class="hint builtin-search-note">
                  搜索密钥与对话密钥独立。搜索工具 <span class="mono">mcp__deepseek__search</span> 默认放行，按成功请求计费（约 5 元 / 1000 次）。
                </p>
              </div>
            </SettingsGroup>
            <SettingsGroup title="内置绘图" :icon="ImageIcon">
              <div class="mcp-builtin">
                <div class="mcp-row">
                  <span class="mcp-status" :class="builtinDrawStatusClass" :title="builtinDrawStatusText"></span>
                  <div class="mcp-main">
                    <span class="mcp-name">
                      AI 绘图
                      <span class="mcp-tag">内置</span>
                    </span>
                    <span class="mcp-sub">{{ builtinDrawStatusText }}</span>
                  </div>
                  <span v-if="mcpBusy" class="mcp-busy" title="正在按最新设置连接…">
                    <span class="proc-spin"></span>
                  </span>
                </div>
                <div class="builtin-search">
                  <div class="builtin-search-row">
                    <label class="builtin-search-label" for="builtin-draw-key">
                      绘图密钥
                      <small>用于绘图服务，密钥仅保存在本机</small>
                    </label>
                    <div class="builtin-search-ctrl">
                      <span class="pass-field">
                        <input
                          id="builtin-draw-key"
                          class="qs-input"
                          :type="showDrawKey ? 'text' : 'password'"
                          :value="draft.drawAPIKey"
                          placeholder="sk-…"
                          spellcheck="false"
                          autocomplete="off"
                          @change="updateBuiltinDrawField('drawAPIKey', ($event.target as HTMLInputElement).value)"
                        />
                        <button
                          class="icon-btn"
                          :title="showDrawKey ? '隐藏密钥' : '显示密钥'"
                          :aria-label="showDrawKey ? '隐藏密钥' : '显示密钥'"
                          @click="showDrawKey = !showDrawKey"
                        >
                          <EyeOffIcon v-if="showDrawKey" />
                          <EyeIcon v-else />
                        </button>
                      </span>
                    </div>
                  </div>
                  <div class="builtin-search-row">
                    <label class="builtin-search-label" for="builtin-draw-base">
                      服务地址
                      <small>留空使用默认地址</small>
                    </label>
                    <div class="builtin-search-ctrl">
                      <input
                        id="builtin-draw-base"
                        class="qs-input"
                        :value="draft.drawBaseURL"
                        placeholder="https://console-wiregpt.originraft.com"
                        spellcheck="false"
                        autocomplete="off"
                        @change="updateBuiltinDrawField('drawBaseURL', ($event.target as HTMLInputElement).value)"
                      />
                    </div>
                  </div>
                </div>
                <p class="hint builtin-search-note">
                  密钥与对话密钥、搜索密钥互相独立；填了密钥才启用（清空即停用）。工具 <span class="mono">mcp__draw__draw</span> 支持文生图与参考图编辑，按绘图服务的实际用量计费；生成的图片保存在当前对话工作区的 <span class="mono">drawings</span> 目录。
                </p>
              </div>
            </SettingsGroup>
            <SettingsGroup title="MCP 服务器" :icon="LayersIcon" :note="`已连接 ${connectedCount} / ${draft.mcpServers.length}`">
              <template #actions>
                <button class="btn-outline" @click="openNewMCP">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.09" stroke-linecap="round" width="14" height="14"><path d="M12 5v14M5 12h14" /></svg>
                  {{ draft.mcpServers.length ? '添加服务器' : '创建第一个' }}
                </button>
              </template>
              <div class="mcp-list">
                <div v-if="!draft.mcpServers.length" class="mcp-empty">尚未配置 MCP 服务器</div>
                <div v-for="s in draft.mcpServers" :key="s.name" class="mcp-row">
                  <span
                    class="mcp-status"
                    :class="!s.enabled ? 'idle' : mcpList.find((x) => x.name === s.name)?.status === 'connected' ? 'ok' : mcpList.find((x) => x.name === s.name)?.status === 'error' ? 'err' : 'idle'"
                    :title="!s.enabled ? '已停用' : mcpList.find((x) => x.name === s.name)?.status === 'connected' ? `已连接 · ${mcpList.find((x) => x.name === s.name)?.toolCount} 工具` : mcpList.find((x) => x.name === s.name)?.status === 'error' ? '连接失败' : '未连接'"
                  ></span>
                  <div class="mcp-main">
                    <span class="mcp-name">
                      {{ s.name }}
                      <span class="mcp-tag">{{ s.type }}</span>
                    </span>
                    <span class="mcp-sub">{{ s.type === 'stdio' ? s.command : s.url }}</span>
                  </div>
                  <span v-if="mcpBusy" class="mcp-busy" title="正在按最新设置连接…">
                    <span class="proc-spin"></span>
                  </span>
                  <div class="mcp-ops">
                    <label class="switch" :title="mcpBusy ? '正在连接…' : s.enabled ? '点击停用' : '点击启用'">
                      <input type="checkbox" :checked="s.enabled" :disabled="mcpBusy" @change="toggleMCPServer(s.name, ($event.target as HTMLInputElement).checked)" :aria-label="`启用 ${s.name}`" />
                      <span></span>
                    </label>
                    <button class="icon-btn" title="编辑" :aria-label="`编辑 ${s.name}`" @click="editMCPServer(s)">
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="14" height="14"><path d="M17 3.5a2.1 2.1 0 0 1 3 3L8 18.5 3 20l1.5-5L17 3.5Z" /></svg>
                    </button>
                    <button class="icon-btn" style="color: var(--text-secondary)" title="删除" :aria-label="`删除 ${s.name}`" @click="removeMCPServer(s.name)">
                      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="14" height="14"><path d="M4 7h16M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2M6.5 7l1 13a1 1 0 0 0 1 .9h7a1 1 0 0 0 1-.9l1-13" /></svg>
                    </button>
                  </div>
                </div>
              </div>
              <p class="hint">新增服务器后立即连接。开启后，该服务器的工具将对模型可见。</p>
            </SettingsGroup>
            <SettingsGroup title="技能目录" :icon="FolderIcon">
              <template #actions>
                <button class="btn-outline" :disabled="!defaultSkillDir" @click="() => { if (defaultSkillDir) onOpenDir(defaultSkillDir); }">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="13" height="13"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" /></svg>
                  打开技能目录
                </button>
              </template>
              <p class="hint">自动扫描各子目录的 <code>SKILL.md</code>，新增或删除技能后会自动更新。</p>
              <div class="skill-dir-row">
                <input
                  class="qs-input grow"
                  placeholder="技能目录路径"
                  v-model="newSkillDir"
                  @keydown.enter.prevent="() => void addSkillDir(newSkillDir)"
                  spellcheck="false"
                />
                <button class="btn-outline" @click="browseSkillDir">浏览</button>
                <button class="btn-outline" :disabled="!newSkillDir.trim()" @click="() => void addSkillDir(newSkillDir)">添加</button>
              </div>
              <div class="skill-dirs" style="margin-top: 8px">
                <div v-if="defaultSkillDir" class="agent-item">
                  <span
                    class="agent-desc grow skill-path open"
                    :title="`打开文件夹:${defaultSkillDir}`"
                    role="button"
                    tabindex="0"
                    @click="onOpenDir(defaultSkillDir)"
                    @keydown.enter.prevent="onOpenDir(defaultSkillDir)"
                    @keydown.space.prevent="onOpenDir(defaultSkillDir)"
                  >{{ defaultSkillDir }}</span>
                  <span class="skill-source-badge default">默认</span>
                </div>
                <div v-if="draft.skillDirs.length === 0" class="hint mt-1.5">未添加自定义技能目录（可选）</div>
                <div v-for="d in draft.skillDirs" :key="d" class="agent-item">
                  <span
                    class="agent-desc grow skill-path open"
                    :title="`打开文件夹:${d}`"
                    role="button"
                    tabindex="0"
                    @click="onOpenDir(d)"
                    @keydown.enter.prevent="onOpenDir(d)"
                    @keydown.space.prevent="onOpenDir(d)"
                  >{{ d }}</span>
                  <span class="skill-source-badge user">用户</span>
                  <button class="icon-btn" title="移除目录" :aria-label="`移除 ${d}`" @click="() => void removeSkillDir(d)">
                    <XSmallIcon />
                  </button>
                </div>
              </div>
              <div v-if="skillError" class="hint" style="color: var(--error); margin-top: 6px">{{ skillError }}</div>
            </SettingsGroup>
            <SettingsGroup title="已扫描技能" :icon="SparkIcon" note="关闭后不再提供给模型，仍保留在列表中">
              <div v-if="(skills || []).length === 0" class="mcp-empty">未扫描到技能</div>
              <div v-else>
                <div v-for="s in skills" :key="s.name" class="skill-row">
                  <span class="skill-icon">
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                      <path v-if="s.source === 'workspace'" d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
                      <path v-else d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" />
                    </svg>
                  </span>
                  <div class="skill-main">
                    <span class="skill-name">
                      {{ s.name }}<span v-if="s.parent" class="skill-parent"> · {{ s.parent }} 的子技能</span>
                    </span>
                    <span class="skill-desc">{{ s.description || '(无描述)' }}</span>
                  </div>
                  <span class="group-tag" :class="s.source === 'default' ? 'builtin' : ''">
                    {{ s.source === 'workspace' ? '工作区' : s.source === 'default' ? '内置' : '用户' }}
                  </span>
                  <label class="switch" :title="!draft.disabledSkills.includes(s.name) ? '点击停用' : '点击启用'">
                    <input type="checkbox" :checked="!draft.disabledSkills.includes(s.name)" @change="toggleSkill(s.name, ($event.target as HTMLInputElement).checked)" :aria-label="`启用技能 ${s.name}`" />
                    <span></span>
                  </label>
                </div>
              </div>
            </SettingsGroup>
          </div>

          <div v-if="loadedTabs.prompts" v-show="activeTab === 'prompts'" class="settings-page">
            <div class="section">
              <PromptsPanel
                :onList="onListPrompts"
                :onSave="onSavePrompt"
                :onReset="onResetPrompt"
                :onPreview="onPreviewPrompt"
                :onExport="onExportPrompts"
                :onOpenDir="onOpenDir"
                :promptDir="promptDir"
              />
            </div>
          </div>

          <div v-if="loadedTabs.system" v-show="activeTab === 'system'" class="settings-page">
            <SettingsGroup title="手机访问" :icon="PhoneIcon">
              <div class="setting-row">
                <div class="setting-label">手机局域网访问<small>开启后，同一局域网内的设备可访问对话。请勿分享带口令的链接。</small></div>
                <div class="setting-ctrl"><button type="button" class="btn-outline" @click="toggleMobileWeb">{{ draft.mobileWebEnabled ? '关闭服务' : '开启服务' }}</button></div>
              </div>
              <div v-if="draft.mobileWebEnabled" class="setting-row">
                <div class="setting-label">手机访问链接<small>关闭服务后再开启会更换口令</small></div>
                <div class="setting-ctrl">
                  <code class="mobile-web-url">{{ mobileWebURLs[0] || '' }}</code>
                  <button type="button" class="btn-outline small" :disabled="!mobileWebURLs.length" @click="copyMobileWebURL(0)">复制</button>
                </div>
              </div>
              <div v-if="draft.mobileWebEnabled && mobileWebURLs.length > 1" class="setting-row">
                <div class="setting-label">备用地址<small>首选地址无法打开时，可尝试其他网卡的地址</small></div>
                <div class="setting-ctrl mobile-web-alt">
                  <div v-for="(u, i) in mobileWebURLs.slice(1)" :key="u" class="mobile-web-alt-row">
                    <code class="mobile-web-url">{{ u }}</code>
                    <button type="button" class="btn-outline small" @click="copyMobileWebURL(i + 1)">复制</button>
                  </div>
                </div>
              </div>
              <div v-if="draft.mobileWebEnabled && mobileWebWarning" class="setting-row">
                <div class="setting-label">防火墙<small class="text-error">{{ mobileWebWarning }}</small></div>
                <div class="setting-ctrl"><button type="button" class="btn-outline small" @click="retryMobileWebFirewall">重新放行</button></div>
              </div>
            </SettingsGroup>
            <SettingsGroup title="诊断日志" :icon="SpeedIcon">
              <template #actions>
                <button class="btn-outline" @click="openPerfLogDir">打开日志目录</button>
              </template>
              <div class="setting-row">
                <div class="setting-label">性能埋点<small>记录慢操作、掉帧和进程资源，不含对话正文。卡顿时按 Ctrl+Alt+P 采集现场</small></div>
                <label class="switch" :title="draft.disablePerfLog ? '点击开启' : '点击关闭'">
                  <input type="checkbox" :checked="!draft.disablePerfLog" @change="set('disablePerfLog', !($event.target as HTMLInputElement).checked)" aria-label="性能埋点" />
                  <span></span>
                </label>
              </div>
              <div class="setting-row">
                <div class="setting-label">上下文埋点<small>记录每轮上下文占用、压缩和工具回填的数据，不含对话正文</small></div>
                <label class="switch" :title="draft.disableCtxLog ? '点击开启' : '点击关闭'">
                  <input type="checkbox" :checked="!draft.disableCtxLog" @change="set('disableCtxLog', !($event.target as HTMLInputElement).checked)" aria-label="上下文埋点" />
                  <span></span>
                </label>
              </div>
            </SettingsGroup>
          </div>
        </div>
      </div>
    </div>

    <!-- 创建 / 编辑 MCP 服务器弹窗 -->
    <div v-if="mcpModalOpen" class="overlay" style="z-index: 95" v-dismiss="() => (mcpModalOpen = false)">
      <div class="dialog mcp-dialog" @click.stop>
        <div class="dlg-head">
          <span class="dlg-title">
            <span class="mono">{{ editingServer ? 'EDIT MCP' : 'NEW MCP' }}</span>
            {{ editingServer ? '编辑 MCP server' : '创建 MCP server' }}
          </span>
          <button class="icon-btn" aria-label="关闭" @click="mcpModalOpen = false">
            <XSmallIcon />
          </button>
        </div>
        <div class="dlg-body">
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">01</span>基础信息</div>
            <label class="dlg-label sub">服务器名称(留空自动生成;仅限字母数字 _ -)</label>
            <input class="qs-input w100" type="text" placeholder="例如:searxng" v-model="mcpDraft.name" spellcheck="false" />
          </div>
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">02</span>传输类型</div>
            <div class="transport-group">
              <button
                v-for="t in ['stdio', 'http', 'sse'] as const"
                :key="t"
                class="chip"
                :class="{ on: mcpDraft.type === t }"
                @click="mcpDraft.type = t"
              >
                {{ t }}
              </button>
            </div>
            <div style="margin-top: 8px">
              <template v-if="mcpDraft.type === 'stdio'">
                <label class="dlg-label sub">启动命令</label>
                <input class="qs-input w100 mono" type="text" placeholder="node C:\searxng-mcp\server.js" v-model="mcpDraft.command" spellcheck="false" />
                <div style="margin-top: 8px">
                  <label class="dlg-label sub">启动参数<span class="hint">逗号分隔,可留空</span></label>
                  <input class="qs-input w100 mono" type="text" placeholder="-y,@modelcontextprotocol/server-filesystem" v-model="mcpDraft.args" spellcheck="false" />
                </div>
              </template>
              <template v-else>
                <label class="dlg-label sub">{{ mcpDraft.type === 'http' ? '端点 URL' : 'SSE 端点 URL' }}</label>
                <input class="qs-input w100 mono" type="text" placeholder="https://example.com/mcp" v-model="mcpDraft.url" spellcheck="false" />
              </template>
            </div>
          </div>
          <div class="dlg-section">
            <details class="adv">
              <summary>高级选项</summary>
              <div class="adv-body">
                <template v-if="mcpDraft.type === 'stdio'">
                  <div>
                    <div class="dlg-label sub">环境变量</div>
                    <textarea class="qs-input w100 mono" rows="3" placeholder="每行 KEY=VALUE" v-model="mcpDraft.env" spellcheck="false" />
                  </div>
                </template>
                <template v-else>
                  <div>
                    <div class="dlg-label sub">请求头</div>
                    <textarea class="qs-input w100 mono" rows="3" placeholder="每行 KEY=VALUE,如 Authorization=Bearer xxx" v-model="mcpDraft.headers" spellcheck="false" />
                  </div>
                </template>
              </div>
            </details>
          </div>
          <div v-if="mcpError" class="hint" style="color: var(--error); margin-bottom: 8px">{{ mcpError }}</div>
        </div>
        <div class="dlg-foot">
          <button class="btn-ghost" @click="mcpModalOpen = false">取消</button>
          <button class="btn-solid" @click="saveMCPServer">
            {{ editingServer ? '保存修改' : '创建并连接' }}
          </button>
        </div>
      </div>
    </div>

    <!-- 编辑模型(表格操作列的「编辑」入口) -->
    <div v-if="modelEditOpen" class="overlay" style="z-index: 95" v-dismiss="closeEditModel">
      <div class="dialog model-dialog" @click.stop>
        <div class="dlg-head">
          <span class="dlg-title">
            <span class="mono">EDIT MODEL</span>
            编辑模型
          </span>
          <button class="icon-btn" aria-label="关闭" @click="closeEditModel">
            <XSmallIcon />
          </button>
        </div>
        <div class="dlg-body">
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">01</span>模型名称</div>
            <input
              class="qs-input w100 mono"
              type="text"
              placeholder="例如 deepseek-flash"
              v-model="modelEditDraft.name"
              spellcheck="false"
              @keydown.enter.prevent="saveModelEdit"
            />
            <div class="dlg-label sub" style="margin-top: 6px">
              改名会同步默认模型、标题模型、图片支持与上下文/生成参数的引用
            </div>
          </div>
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">02</span>上下文上限</div>
            <div class="model-edit-row">
              <label class="dlg-label sub" for="model-edit-input">最大输入</label>
              <input
                id="model-edit-input"
                class="qs-input mono"
                type="text"
                placeholder="留空 = 自动匹配"
                v-model="modelEditDraft.input"
                spellcheck="false"
              />
            </div>
            <div class="model-edit-row">
              <label class="dlg-label sub" for="model-edit-output">最大输出</label>
              <input
                id="model-edit-output"
                class="qs-input mono"
                type="text"
                placeholder="留空 = 不限制"
                v-model="modelEditDraft.output"
                spellcheck="false"
              />
            </div>
            <div class="dlg-label sub" style="margin-top: 6px">
              支持 128k / 1m 简写或具体 token 数;输入留空时按内置模型表自动匹配(未收录按 128K 估算)
            </div>
          </div>
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">03</span>图片输入</div>
            <div class="setting-row">
              <div class="setting-label">
                支持图片输入<small>开启后，图片附件会直接发送给该模型</small>
              </div>
              <label class="switch" title="点击切换">
                <input type="checkbox" v-model="modelEditDraft.vision" aria-label="支持图片输入" />
                <span></span>
              </label>
            </div>
          </div>
          <div v-if="modelEditErr" class="hint" style="color: var(--error); margin-bottom: 8px">{{ modelEditErr }}</div>
        </div>
        <div class="dlg-foot">
          <button class="btn-ghost" @click="closeEditModel">取消</button>
          <button class="btn-solid" @click="saveModelEdit">保存</button>
        </div>
      </div>
    </div>
  </div>
</template>
