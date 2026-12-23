<script setup lang="ts">
import { ref, computed, watch, nextTick, onBeforeUnmount } from 'vue';
import type { MCPServer, MCPStatus, MobileWebStatus, OCRStatus, PromptInfo, Settings, Skill } from '../types';
import { THINKING_LEVELS, COLLAB_MAX_AGENTS_CEILING, normalizeThinking } from '../types';
import { CloseIcon, EditIcon, EyeIcon, EyeOffIcon, TrashIcon, XSmallIcon } from './icons';
import PromptsPanel from './PromptsPanel.vue';
import FontPicker from './FontPicker.vue';
import { SOUND_STYLES, previewSound } from '../utils/notification';
import { useSettingsScan } from '../composables/useSettingsScan';
import { builtinContextLimit, fmtTokens, parseTokenCount } from '../utils/context';
import { shellToolName } from '../utils/toolNames';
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
  { key: 'basic', label: '基本' },
  { key: 'models', label: '模型' },
  { key: 'mcpskills', label: 'MCP/SKILLS' },
  { key: 'tools', label: '工具列表' },
  { key: 'prompts', label: '提示词' },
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
const BUILTIN_TOOLS = computed<{ name: string; desc: string; readOnly?: boolean; alwaysAsk?: boolean; alwaysAuto?: boolean }[]>(() => {
  // 命令执行工具的名字 = 本机 shell 名(后端下发),权限/禁用开关按名字存
  const shell = shellToolName();
  return [
  { name: 'ls', desc: '列出目录内容，支持递归、文件名、路径和类型过滤和分页', readOnly: true },
  { name: 'read', desc: '分段读取文本文件，支持指定行号和超长行续读', readOnly: true },
  { name: 'view_image', desc: '查看图片真实内容(模型支持读图时直接附到上下文,否则交给设置中的读图模型代看)', readOnly: true },
  { name: 'write', desc: '创建或整体覆盖文件，工作区外写入需确认' },
  { name: 'edit', desc: '按原文精确替换，支持同文件批量编辑，工作区外修改需确认' },
  { name: 'grep', desc: '搜索纯文本或正则表达式，支持上下文、文件过滤和命中统计', readOnly: true },
  { name: 'memory', desc: '读写长期记忆(add 记住 / remove 删除;scope: project 工作区 / global 全局)' },
  { name: 'use_skill', desc: '加载技能(Skill)正文', readOnly: true },
  { name: shell, desc: '执行命令行命令(工具名即本机 shell 名;极危命令由本地黑名单直接拒绝,其余不再逐次确认;background 可后台启动)', alwaysAuto: true },
  { name: 'background', desc: '管理后台任务(action: read 读输出 / wait 等结束 / kill 终止;read、wait 免确认,仅 kill 需确认)' },
  { name: 'web_fetch', desc: '抓取网页转 Markdown 正文(HTTP 直取,JS 页面自动用无头浏览器渲染)', readOnly: true },
  { name: 'show_files', desc: '把成果文件作为交付物展示给用户(卡片可查看内容/预览/打开/另存/打开所在位置;仅在真正交付时调用)', readOnly: true },
  ];
});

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
const loopPresets = [
  { name: '快速', loopRounds: 5, loopStall: 2, loopBudget: 30000 },
  { name: '标准', loopRounds: 12, loopStall: 3, loopBudget: 100000 },
  { name: '严格', loopRounds: 30, loopStall: 5, loopBudget: 300000 },
];
function applyLoopPreset({ loopRounds, loopStall, loopBudget }: typeof loopPresets[number]) {
  draft.value = { ...draft.value, loopRounds, loopStall, loopBudget };
  void saveNow(draft.value);
}
const loopLimits = [
  ['loopRounds', 'Loop 最大验收次数', '含交付复核，继续任务时累计。默认 12 次。', 1, 100],
  ['loopStall', '连续停滞次数', '通过项或可核实的错误数没有改善时暂停。默认 3 次。', 1, 30],
  ['loopBudget', '验收 Token 预算', '仅统计验收模型用量。达到后不再发起新验收请求，单次可超出；0 不限。', 0, 100000000],
] as const;
function updateLoopLimit(key: typeof loopLimits[number][0], event: Event, low: number, high: number) {
  const input = event.target as HTMLInputElement;
  const value = Number.isFinite(input.valueAsNumber) ? Math.min(high, Math.max(low, Math.trunc(input.valueAsNumber))) : draft.value[key];
  input.value = String(value);
  set(key, value);
}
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
  if (draft.value.defaultModel === m) next = { ...next, defaultModel: models.length ? models[0] : '' };
  draft.value = next;
  void saveNow(next);
};

const setDefault = (m: string) => {
  if (draft.value.models.includes(m)) set('defaultModel', m);
};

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
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
              <template v-if="t.key === 'basic'"><rect x="3" y="3" width="18" height="18" rx="2" /><path d="M3 9h18M9 3v18" /></template>
              <template v-else-if="t.key === 'models'"><rect x="4" y="7" width="16" height="10" rx="2" /><path d="M8 21h8M12 17v4" /></template>
              <template v-else-if="t.key === 'mcpskills'"><path d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" /></template>
              <template v-else-if="t.key === 'tools'"><path d="M14.5 6.5a4.2 4.2 0 1 1 3 7.2l-9.5 9.5a2.1 2.1 0 0 1-3-3l9.5-9.5a4.2 4.2 0 0 1 0-4.2Z" /><path d="m14.5 6.5 3-3" /></template>
              <template v-else><path d="M8 3h8l4 4v14H4V3h4Z" /><path d="M8 10h8M8 14h6" /></template>
            </svg>
            <span class="set-tab-label" :data-label="t.label">{{ t.label }}</span>
            <span v-if="t.key === 'mcpskills' && draft.mcpServers.length > 0" class="nav-count">{{ draft.mcpServers.length }}</span>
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
          <!-- ===== 基本:外观 / 对话 / 快捷键 ===== -->
          <div v-if="loadedTabs.basic" v-show="activeTab === 'basic'">
            <div class="section">
              <div class="section-head">
                <span class="section-no">01</span>
                <span class="section-title">外观</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  主题<small>深浅模式</small>
                </div>
                <div class="setting-ctrl">
                  <div class="seg" role="radiogroup" aria-label="主题">
                    <button type="button" :class="{ on: draft.theme === 'dark' }" @click="set('theme', 'dark')">深色</button>
                    <button type="button" :class="{ on: draft.theme === 'light' }" @click="set('theme', 'light')">浅色</button>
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
                    style="width: 140px"
                    :value="draft.uiFontSize"
                    @change="set('uiFontSize', Number(($event.target as HTMLSelectElement).value))"
                    aria-label="界面字号"
                  >
                    <option v-for="n in UI_FONT_OPTIONS" :key="n" :value="n">
                      {{ n === 13 ? '标准 · 13px' : n === 12 ? '小 · 12px' : n === 14 ? '大 · 14px' : `${n}px` }}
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
                    style="width: 140px"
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
                    :width="160"
                    @update:modelValue="set('fontFamily', $event)"
                  />
                </div>
              </div>
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">02</span>
                <span class="section-title">对话</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">手机局域网访问<small>启用后同一网络设备可访问；请勿分享带口令链接</small></div>
                <div class="setting-ctrl"><button type="button" class="btn-outline" @click="toggleMobileWeb">{{ draft.mobileWebEnabled ? '关闭服务' : '开启服务' }}</button></div>
              </div>
              <div v-if="draft.mobileWebEnabled" class="setting-row">
                <div class="setting-label">手机访问链接<small>仅持有此随机口令的设备可打开；关闭后再开启会换新口令</small></div>
                <div class="setting-ctrl">
                  <code class="mobile-web-url">{{ mobileWebURLs[0] || '' }}</code>
                  <button type="button" class="btn-outline small" :disabled="!mobileWebURLs.length" @click="copyMobileWebURL(0)">复制</button>
                </div>
              </div>
              <div v-if="draft.mobileWebEnabled && mobileWebURLs.length > 1" class="setting-row">
                <div class="setting-label">备用地址<small>首选地址打不开时换一条（多网卡或虚拟网卡时用得上）</small></div>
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
              <div class="setting-row">
                <div class="setting-label">
                  回复语言<small>注入系统提示词,强制模型使用该语言回复</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    class="qs-input"
                    style="width: 140px"
                    :value="draft.language ?? '中文'"
                    @input="setInput('language', ($event.target as HTMLInputElement).value.trim() || '中文')"
                    placeholder="中文"
                    aria-label="回复语言"
                  />
                </div>
              </div>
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
                  历史保留<small>超过上限的会话将自动清理(不可恢复)</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    style="width: 140px"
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
                  启动时<small>打开新对话或恢复上次的对话</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    style="width: 140px"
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
                  保留空分组<small>分组模式下一个项目的对话被删空后仍保留该分组,方便继续在该项目下新建对话;空分组默认折叠,悬停组头时右侧出现垃圾桶可移除</small>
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
              <div class="setting-row">
                <div class="setting-label">
                  平滑流式输出<small>正文逐字连续出现;关闭后改为按整句/短时分批跳出</small>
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
              <div class="setting-row">
                <div class="setting-label">
                  通知提示音<small>授权请求 / 问卷提问 / 任务完成时播放不同提示音</small>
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
                  通知声音<small>{{ soundStyleHint }}</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    style="width: 140px"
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
                  提示音响度<small>混在音乐/视频里听不清时可调大;100% 为标准,超过 100% 由压限器接住不破音</small>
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
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">03</span>
                <span class="section-title">快捷键</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">折叠 / 展开侧栏</div>
                <div class="setting-ctrl">
                  <span class="kbd">Ctrl</span><span class="hint">+</span><span class="kbd">B</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">新建会话</div>
                <div class="setting-ctrl">
                  <span class="kbd">Ctrl</span><span class="hint">+</span><span class="kbd">N</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">打开设置</div>
                <div class="setting-ctrl">
                  <span class="kbd">Ctrl</span><span class="hint">+</span><span class="kbd">,</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  打开 / 关闭设置<small>备用键(设置项 settingsShortcut 可改,界面暂无录制入口)</small>
                </div>
                <div class="setting-ctrl">
                  <span class="kbd">Ctrl</span><span class="hint">+</span><span class="kbd">Alt</span
                  ><span class="hint">+</span><span class="kbd">K</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">抓性能现场<small>记录前端状态并转储 goroutine(用于卡顿诊断)</small></div>
                <div class="setting-ctrl">
                  <span class="kbd">Ctrl</span><span class="hint">+</span><span class="kbd">Alt</span
                  ><span class="hint">+</span><span class="kbd">P</span>
                </div>
              </div>
            </div>
          </div>

          <!-- ===== 模型:服务配置 / 模型列表 / 默认模型 / 生成参数 ===== -->
          <div v-if="loadedTabs.models" v-show="activeTab === 'models'">
            <div class="section">
              <div class="section-head">
                <span class="section-no">01</span>
                <span class="section-title">服务配置</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  API 地址<small>兼容 OpenAI 格式的服务端点</small>
                </div>
                <div class="setting-ctrl wide">
                  <input
                    class="qs-input"
                    placeholder="https://api.deepseek.com/v1"
                    :value="draft.apiServer"
                    @input="setInput('apiServer', ($event.target as HTMLInputElement).value)"
                    spellcheck="false"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  API 密钥<small>仅保存在本机,不随对话上传</small>
                </div>
                <div class="setting-ctrl wide">
                  <span class="pass-field" style="flex: 1; position: relative; display: flex; align-items: center; min-width: 0">
                    <input
                      class="qs-input"
                      style="flex: 1; min-width: 0; padding-right: 30px"
                      :type="showKey ? 'text' : 'password'"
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
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">02</span>
                <span class="section-title">模型列表</span>
                <button
                  v-if="!addingModel"
                  class="btn-outline model-add-open"
                  title="添加模型(可从 API 的 /models 列表中选择,也可自行输入)"
                  @click="openAddModel"
                >
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" width="13" height="13"><path d="M12 5v14M5 12h14" /></svg>
                  添加模型
                </button>
              </div>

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

              <div v-if="draft.models.length === 0 && !addingModel" class="mcp-empty">暂无模型,点击右上角「添加模型」</div>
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
              <div class="hint" style="margin-top: 6px">
                列表只用于查看与切换;点击「编辑」修改模型名称、输入上下文、输出上限与图片支持
              </div>
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">03</span>
                <span class="section-title">默认模型</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  默认对话模型<small>新会话使用的模型</small>
                </div>
                <div class="setting-ctrl">
                  <select class="qs-input" style="width: 220px" :value="draft.defaultModel" @change="setDefault(($event.target as HTMLSelectElement).value)" aria-label="默认对话模型">
                    <option v-if="draft.models.length === 0" value="">(暂无模型,请先添加)</option>
                    <option v-for="m in draft.models" :key="m" :value="m">{{ m }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  标题生成模型<small>生成对话标题与摘要,建议低成本</small>
                </div>
                <div class="setting-ctrl">
                  <select class="qs-input" style="width: 220px" :value="draft.titleModel" @change="set('titleModel', ($event.target as HTMLSelectElement).value)" aria-label="标题生成模型">
                    <option value="">(不生成,用文本截断)</option>
                    <option v-for="m in draft.models" :key="m" :value="m">{{ m }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  读图模型<small>当前模型不支持图片输入时,由它代看图片;候选限「支持图片输入」的模型</small>
                </div>
                <div class="setting-ctrl">
                  <select class="qs-input" style="width: 220px" :value="draft.visionHelperModel" @change="set('visionHelperModel', ($event.target as HTMLSelectElement).value)" aria-label="读图模型">
                    <option value="">(未配置:不支持看图的模型无法读图)</option>
                    <option v-for="m in draft.visionModels" :key="m" :value="m">{{ m }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  压缩模型<small>压缩上下文的子 agent 用它;上下文窗口必须不小于当前对话模型,否则自动回退到对话模型</small>
                </div>
                <div class="setting-ctrl">
                  <select class="qs-input" style="width: 220px" :value="draft.compactModel" @change="set('compactModel', ($event.target as HTMLSelectElement).value)" aria-label="压缩模型">
                    <option value="">(跟随当前对话模型)</option>
                    <option v-for="m in draft.models" :key="m" :value="m">{{ m }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  Loop 验收模型<small>负责清单和复核，需支持工具调用。含图片时若所选模型不支持视觉，自动跟随对话模型。</small>
                </div>
                <div class="setting-ctrl">
                  <select class="qs-input" style="width: 220px" :value="draft.loopModel" @change="set('loopModel', ($event.target as HTMLSelectElement).value)" aria-label="Loop 验收模型">
                    <option value="">(跟随当前对话模型)</option>
                    <option v-for="m in draft.models" :key="m" :value="m">{{ m }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">验收策略<small>一键设置轮次、停滞和预算，不降低通过标准。</small></div>
                <div class="setting-ctrl flex gap-2">
                  <button v-for="p in loopPresets" :key="p.name" class="qs-input cursor-pointer" :title="`${p.loopRounds} 轮 · 停滞 ${p.loopStall} 次 · ${p.loopBudget} tokens`" @click="applyLoopPreset(p)">{{ p.name }}</button>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">自动截图 · Windows<small>留空关闭。所有对话视觉验收时，会将指定标题的窗口画面发送给验收模型。避免重名及敏感内容。</small></div>
                <input class="qs-input" placeholder="完整窗口标题" :value="draft.loopWindow" @change="set('loopWindow', ($event.target as HTMLInputElement).value.trim())" />
              </div>
              <div v-for="[key, label, hint, low, high] in loopLimits" :key="key" class="setting-row">
                <div class="setting-label">{{ label }}<small>{{ hint }}</small></div>
                <div class="setting-ctrl">
                  <input type="number" class="qs-input" style="width: 130px" :aria-label="label" :min="low" :max="high" :value="draft[key]"
                    @change="updateLoopLimit(key, $event, low, high)" />
                </div>
              </div>
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">04</span>
                <span class="section-title">生成参数</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  思考强度<small>新建对话默认的思考强度;对话界面的档位按钮会按所选模型自动适配可选档位,且只对当前对话生效(关不掉思考的模型会退化为「跟随默认」)</small>
                </div>
                <div class="setting-ctrl">
                  <select
                    class="qs-input"
                    style="width: 140px"
                    :value="draft.defaultThinking"
                    aria-label="默认思考强度"
                    @change="set('defaultThinking', normalizeThinking(($event.target as HTMLSelectElement).value) ?? 'medium')"
                  >
                    <option v-for="o in THINKING_LEVELS" :key="o.value" :value="o.value">{{ o.label }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  压缩阈值<small>上下文占比达到该值后,工具调用回合中会自动压缩旧消息以腾出预算,目的是让当前任务继续跑下去</small>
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
              <div class="setting-row"><div class="setting-label">性能埋点<small>卡顿诊断:记录慢操作/掉帧/长任务/进程资源(不含对话正文);卡顿时按 Ctrl+Alt+P 抓现场</small></div><div class="setting-ctrl"><button class="btn-ghost" @click="openPerfLogDir">打开日志目录</button><label class="switch" :title="draft.disablePerfLog ? '点击开启' : '点击关闭'"><input type="checkbox" :checked="!draft.disablePerfLog" @change="set('disablePerfLog', !($event.target as HTMLInputElement).checked)" aria-label="性能埋点" /><span></span></label></div></div>
              <div class="setting-row"><div class="setting-label">上下文埋点<small>记录每轮上下文占用/压缩/工具回填的量化日志(不含对话正文),写入数据目录 logs,用于诊断压缩效果</small></div><div class="setting-ctrl"><label class="switch" :title="draft.disableCtxLog ? '点击开启' : '点击关闭'"><input type="checkbox" :checked="!draft.disableCtxLog" @change="set('disableCtxLog', !($event.target as HTMLInputElement).checked)" aria-label="上下文埋点" /><span></span></label></div></div>
            </div>
          </div>

          <!-- ===== MCP / SKILLS:MCP 服务器与技能(两者都是「能力来源」,合并为一页) ===== -->
          <div v-if="loadedTabs.mcpskills" v-show="activeTab === 'mcpskills'">
          <section class="set-section">
            <div class="mcp-toolbar">
              <span class="hint">
                已连接 <b style="color: var(--success)">{{ connectedCount }}</b> / {{ draft.mcpServers.length }} 台服务器
              </span>
            </div>

            <div v-if="mcpError" class="hint" style="color: var(--error); margin: 0 0 8px">{{ mcpError }}</div>

            <!-- 内置 server:进程内运行,无需安装(可关闭) -->
            <div class="section">
              <div class="section-head">
                <span class="section-no">01</span>
                <span class="section-title">内置网页搜索</span>
              </div>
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
                    <small>服务地址固定为 DeepSeek 官方,无需填写;仅保存在本机</small>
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
                进程内运行,无需安装:模型调用 <span class="mono">mcp__deepseek__search</span> 检索网页,只读工具默认放行。密钥独立于对话密钥;搜索按成功请求计费(约 5 元 / 1000 次)。
              </p>
            </div>
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">02</span>
                <span class="section-title">外部服务器</span>
              </div>
              <div class="mcp-list">
              <div v-if="draft.mcpServers.length === 0" class="mcp-empty">
                尚未配置 MCP server
                <br />
                <button class="btn-outline" @click="openNewMCP">创建第一个</button>
              </div>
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
            </div>

            <p class="hint" style="margin-top: 10px">MCP(Model Context Protocol)让 Felix 可以调用外部工具与数据源。新增服务器后立即连接;每行的开关就是唯一的启停入口——开启即代表该 MCP 的工具对模型可见。</p>
          </section>

          <!-- 技能 -->
          <section class="set-section">
            <div class="mcp-toolbar">
              <span class="hint">技能为可复用的对话能力,按来源分组管理。目录下每个子目录的 <code>SKILL.md</code> 会被扫描,新增/删除后自动更新。</span>
              <button class="btn-outline" @click="() => { if (defaultSkillDir) onOpenDir(defaultSkillDir); }">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="13" height="13"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" /></svg>
                打开技能目录
              </button>
            </div>

            <!-- 目录管理 -->
            <div class="section">
              <div class="section-head">
                <span class="section-no">03</span>
                <span class="section-title">技能目录</span>
              </div>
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
              <div v-if="draft.skillDirs.length === 0" class="hint" style="margin-top: 6px">未添加用户技能目录(可选)</div>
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
            </div>

            <!-- 技能列表(行 + 开关) -->
            <div class="section">
              <div class="section-head">
                <span class="section-no">04</span>
                <span class="section-title">已扫描技能</span>
                <span class="group-note">开关只决定是否提供给模型(关闭的技能仍在此列出)</span>
              </div>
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
            </div>
          </section>
          </div>

          <!-- ===== 工具列表 ===== -->
          <div v-if="loadedTabs.tools" v-show="activeTab === 'tools'">
          <section class="set-section">
            <!-- 01 统一审批 -->
            <div class="section">
              <div class="section-head">
                <span class="section-no">01</span>
                <span class="section-title">审批模式</span>
              </div>
              <div class="approval-row">
              <div class="approval-main">
                <span class="approval-name">统一审批 <span class="group-tag builtin">全局默认</span></span>
                <span class="approval-desc">决定工具调用的默认授权方式;下方单个工具可单独覆盖。</span>
              </div>
              <div class="seg" role="radiogroup" aria-label="统一审批模式">
                <button type="button" title="询问:每次工具调用都先确认" :class="{ on: draft.permissionMode === 'ask' }" @click="set('permissionMode', 'ask')">ask</button>
                <button type="button" title="自动:写操作在工作区内直接执行" :class="{ on: draft.permissionMode === 'auto' }" @click="set('permissionMode', 'auto')">auto</button>
                <button type="button" :class="{ on: draft.permissionMode === 'yolo' }" @click="set('permissionMode', 'yolo')">YOLO</button>
              </div>
            </div>

            <!-- 01b 自动批准模式(影响新建对话的默认开关) -->
            <div class="approval-row">
              <div class="approval-main">
                <span class="approval-name">自动批准模式</span>
                <span class="approval-desc">开启后,新建的对话默认打开输入区的「自动批准」;已存在的对话不受影响。</span>
              </div>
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
            </div>

            <!-- 02 内置工具 -->
            <div class="section">
              <div class="section-head">
                <span class="section-no">02</span>
                <span class="section-title">内置工具</span>
                <span class="group-note">每个工具可设「自动允许 / 询问」</span>
              </div>
              <div v-for="t in BUILTIN_TOOLS" :key="t.name" class="tool-row">
              <span class="tool-icon">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                  <path d="M14.5 6.5a4.2 4.2 0 1 1 3 7.2l-9.5 9.5a2.1 2.1 0 0 1-3-3l9.5-9.5a4.2 4.2 0 0 1 0-4.2Z" />
                </svg>
              </span>
              <div class="tool-main">
                <span class="tool-name">{{ t.name }}</span>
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
            <div class="tool-row">
              <span class="tool-icon">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                  <path d="M4 7V4h3M17 4h3v3M20 17v3h-3M7 20H4v-3M8 8h8v8H8z" />
                </svg>
              </span>
              <div class="tool-main">
                <span class="tool-name">ocr <span class="group-tag builtin">默认关闭</span></span>
                <span class="tool-desc">识别图片文字并返回文本与坐标(需下载 OCR 推理引擎与模型;软件默认不打包)</span>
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
            </div>

            <!-- 03 协同 agent 数量上限 -->
            <div class="section">
              <div class="section-head">
                <span class="section-no">03</span>
                <span class="section-title">协同 agent</span>
              </div>
              <div class="approval-row">
                <div class="approval-main">
                  <span class="approval-name">最大协同 agent 数</span>
                  <span class="approval-desc">同一对话最多允许同时存在多少个未完成且未销毁的协同 agent(含出错待重试的);最左端 0 为关闭派单,默认 5,右端最多 12。超出时 agent_spawn 会返回当前实际上限。</span>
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
            </div>
          </section>
          </div>

          <!-- ===== 提示词 ===== -->
          <div v-if="loadedTabs.prompts" v-show="activeTab === 'prompts'">
          <section class="set-section">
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
          </section>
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
            <div class="approval-row" style="margin-bottom: 0">
              <div class="approval-main">
                <span class="approval-name">支持图片输入</span>
                <span class="approval-desc">开启后,发送图片附件时直接以图片消息投递给该模型</span>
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