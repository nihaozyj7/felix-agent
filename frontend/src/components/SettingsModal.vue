<script setup lang="ts">
import { ref, computed, watch, nextTick, onBeforeUnmount } from 'vue';
import type { MCPServer, MCPStatus, PromptInfo, Settings, ShortcutConfig, Skill } from '../types';
import { THINKING_LEVELS } from '../types';
import { CloseIcon, EditIcon, EyeIcon, EyeOffIcon, TrashIcon, XSmallIcon } from './icons';
import PromptsPanel from './PromptsPanel.vue';
import FontPicker from './FontPicker.vue';
import { SOUND_STYLES, previewSound } from '../utils/notification';
import { useSettingsScan } from '../composables/useSettingsScan';
import { useSectionNav } from '../composables/useSectionNav';
import { builtinContextLimit, fmtTokens, parseTokenCount } from '../utils/context';
import type { ModelContexts } from '../utils/context';
import type { ModelParams } from '../utils/sampling';
import { PARAM_INHERIT, paramOf } from '../utils/sampling';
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
  /** 提示词:覆盖目录(展示 + 打开) */
  promptDir: string;
}>();

/** 设置分区(顶部横向导航;点击为锚点滚动,不再切换页面) */
const SET_TABS = [
  { key: 'appearance', label: '基本' },
  { key: 'models', label: '模型' },
  { key: 'mcp', label: 'MCP' },
  { key: 'skills', label: '技能' },
  { key: 'tools', label: '工具' },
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
const BUILTIN_TOOLS: { name: string; desc: string; readOnly?: boolean; alwaysAsk?: boolean }[] = [
  { name: 'ls', desc: '列出目录内容(depth 递归层级,按 .gitignore 过滤)', readOnly: true },
  { name: 'read', desc: '读取文件内容(start_line/end_line 行号区间,可翻页大文件)', readOnly: true },
  { name: 'view_image', desc: '查看图片真实内容(模型支持读图时直接附到上下文,否则交给设置中的读图模型代看)', readOnly: true },
  { name: 'view_video', desc: '查看视频内容(传视频文件,或一组连续图片帧+帧间隔由工具合成 480P 视频;模型支持视频时直接附到上下文,否则交给视频代看模型)', readOnly: true },
  { name: 'screenshot', desc: '页面截图(无头浏览器渲染 url / 本地文件 / 内联 html,按多个视口拍图供视觉自检;工作区外路径需确认)', readOnly: true },
  { name: 'write', desc: '写入文件(整体覆盖,传 {path,content},限工作区内)' },
  { name: 'edit', desc: '精确文本替换(传 {path,old,new,replace_all},old 匹配处替换,自动兼容 CRLF/LF 与 BOM,限工作区内)' },
  { name: 'glob', desc: '按模式递归搜索文件(支持 **)', readOnly: true },
  { name: 'grep', desc: '递归搜索文本', readOnly: true },
  { name: 'memory', desc: '读写长期记忆(add 记住 / remove 删除;scope: project 工作区 / global 全局)' },
  { name: 'use_skill', desc: '加载技能(Skill)正文', readOnly: true },
  { name: 'run_command', desc: '执行命令行命令(yolo 低危放行,高危仍确认;background 可后台启动)', alwaysAsk: true },
  { name: 'background', desc: '管理后台任务(action: read 读输出 / wait 等结束 / kill 终止;read、wait 免确认,仅 kill 需确认)' },
  { name: 'web_fetch', desc: '抓取网页转 Markdown 正文(HTTP 直取,JS 页面自动用无头浏览器渲染)', readOnly: true },
  { name: 'show_files', desc: '把成果文件作为交付物展示给用户(卡片可查看内容/预览/打开/另存/打开所在位置;仅在真正交付时调用)', readOnly: true },
  { name: 'desktop', desc: '操作本机桌面 GUI:windows 列窗口、shot 截窗口图、wait 等窗口(只读免确认);click/drag/type/key/focus/launch/close 会真的操作电脑需确认。鼠标坐标一律相对窗口客户区,不接受屏幕绝对坐标', alwaysAsk: true },
];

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

const DEFAULT_SC: ShortcutConfig = { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' };

/** 快捷键键名 → 显示名 */
function codeLabel(code: string): string {
  const map: Record<string, string> = {
    Comma: ',', Period: '.', Slash: '/', Semicolon: ';', Quote: "'", Backquote: '`',
    BracketLeft: '[', BracketRight: ']', Minus: '-', Equal: '=', Backslash: '\\',
    Space: '空格', Enter: '回车', Tab: 'Tab', Backspace: '退格', Delete: 'Del', Escape: 'Esc',
    ArrowUp: '↑', ArrowDown: '↓', ArrowLeft: '←', ArrowRight: '→',
  };
  if (map[code]) return map[code];
  const m = /^Key([A-Z])$/.exec(code);
  if (m) return m[1];
  const d = /^Digit([0-9])$/.exec(code);
  if (d) return d[1];
  if (/^F\d{1,2}$/.test(code)) return code;
  return code;
}

/** 与内置快捷键的冲突检测 */
function shortcutConflict(s: ShortcutConfig): string | null {
  const ctrl = !!s.ctrl, alt = !!s.alt, shift = !!s.shift, meta = !!s.meta, code = s.code;
  if (ctrl && !alt && !shift && !meta && code === 'KeyB') return '折叠侧栏';
  if (ctrl && !alt && !shift && !meta && code === 'KeyN') return '新建会话';
  if (ctrl && !alt && !shift && !meta && code === 'Comma') return '打开设置(Ctrl+,)';
  if (code === 'Enter') return '发送消息';
  return null;
}

/* ---------- 状态 ---------- */
const draft = ref<Settings>(props.initial);

/* 顶部导航(锚点滚动 + 高亮)由 composables/useSectionNav 持有 */
const { activeTab, contentEl, scrollToSection, onContentScroll, resetNav } = useSectionNav(SET_TABS);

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
});
const { mcpStatus, mcpError, skills, defaultSkillDir, skillError, startAutoScan, stopAutoScan } = scan;

/* MCP 编辑表单 */
const mcpDraft = ref<MCPServerDraft>(emptyServerDraft());
const editingServer = ref<string | null>(null);
const mcpModalOpen = ref(false);

/* 技能:待添加的目录输入框 */
const newSkillDir = ref('');

/* 底部保存状态 */
const saveState = ref('● 已保存');
let saveTimer: number | null = null;

/* 系统已安装字体(后端 ListSystemFonts 获取;为空时仅显示「跟随系统」) */
const sysFonts = ref<string[]>([]);

/* 自定义快捷键录制 */
const recording = ref(false);
const recText = ref<string | null>(null);

/* 打开时同步草稿(仅打开瞬间,不跟随外部 initial 变化,避免保存循环重置输入)。
 * immediate:组件由外层 v-if 控制、仅在打开时创建,创建瞬间即执行重置。 */
watch(
  () => props.open,
  (open) => {
    if (!open) {
      stopAutoScan();
      return;
    }
    /* 浅拷贝 initial:后续所有修改均走不可变更新(见 set/各 toggle),不可原地改嵌套数组 */
    draft.value = { ...props.initial };
    /* 打开时复位导航并回到顶部(上一次浏览位置不保留) */
    void nextTick(() => resetNav());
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
    recording.value = false;
    recText.value = null;
    setToast.value = null;
    saveState.value = '● 已保存';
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

/* 卸载时清理保存状态定时器与自动扫描 */
onBeforeUnmount(() => {
  if (saveTimer !== null) window.clearTimeout(saveTimer);
  if (setToastTimer !== null) window.clearTimeout(setToastTimer);
  stopAutoScan();
});

/* 录制自定义快捷键:在全局 keydown 捕获阶段处理(设置面板打开且录制中才生效)。
 * 注意:Vue 的 watch 始终注册(不受 open 影响),没有 React hooks 顺序问题。 */
watch(
  () => [props.open, recording.value] as const,
  ([open, rec]) => {
    if (!open || !rec) return;
    const onKey = (e: KeyboardEvent) => {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (e.key === 'Escape') {
        cancelRecord();
        return;
      }
      if (!e.code || /^(Control|Alt|Shift|Meta)$/.test(e.key)) return;
      const s: ShortcutConfig = { ctrl: e.ctrlKey, alt: e.altKey, shift: e.shiftKey, meta: e.metaKey, code: e.code };
      /* 必须含修饰键:避免纯字母键在任何输入框打字时误触发 */
      if (!s.ctrl && !s.alt && !s.meta) {
        recText.value = '需包含 Ctrl / Alt / Cmd 组合键';
        window.setTimeout(() => {
          if (recording.value) recText.value = '按下新快捷键…';
        }, 1200);
        return;
      }
      const conflict = shortcutConflict(s);
      if (conflict) {
        recText.value = `与「${conflict}」冲突`;
        window.setTimeout(() => {
          if (recording.value) recText.value = '按下新快捷键…';
        }, 1200);
        return;
      }
      /* 基于最新草稿写入,避免覆盖录制期间用户修改的其他设置 */
      const next = { ...draft.value, settingsShortcut: s };
      draft.value = next;
      props.onSave(next);
      markSaving();
      cancelRecord();
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }
);

/** 更新草稿并立即持久化(设置项变更即生效,无需保存按钮) */
const set = <K extends keyof Settings>(k: K, v: Settings[K]) => {
  const next = { ...draft.value, [k]: v };
  draft.value = next;
  props.onSave(next);
  markSaving();
};



/** 打开性能日志目录(%AppData%\\Felix\\logs):卡顿发生后直接翻 perf-*.jsonl */
const openPerfLogDir = async () => {
  const app = window.go?.main?.App;
  if (!app?.PerfLogDir) return;
  const dir = await app.PerfLogDir().catch(() => '');
  if (dir) await app.OpenExternal(dir).catch(() => undefined);
};

/** 视频抽帧帧率:输入框是字符串,这里解析并夹到 0.1~10(非法/空 = 回退默认 2) */
const setVideoFps = (raw: string) => {
  const n = Number(raw);
  const v = Number.isFinite(n) && n >= 0.1 && n <= 10 ? Math.round(n * 10) / 10 : 2;
  set('videoFps', v);
};

/** 底部保存状态:保存中… → ● 已保存 */
const markSaving = () => {
  saveState.value = '保存中…';
  if (saveTimer !== null) window.clearTimeout(saveTimer);
  saveTimer = window.setTimeout(() => {
    saveState.value = '● 已保存';
  }, 500);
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
  /** 生成参数:留空 = 跟随全局(空串不能当 0,温度 0 是合法取值) */
  temp: '',
  topP: '',
  vision: false,
  video: false,
});
const modelEditErr = ref<string | null>(null);

/** 打开编辑弹层:用当前模型配置回填草稿(输入/输出按原始数字回填,便于二次编辑) */
const openEditModel = (m: string) => {
  const c = ctxOf(m);
  const p = paramOf(m, draft.value.modelParams);
  modelEditName.value = m;
  modelEditDraft.value = {
    name: m,
    input: c.input > 0 ? String(c.input) : '',
    output: c.output > 0 ? String(c.output) : '',
    temp: p.temperature >= 0 ? String(p.temperature) : '',
    topP: p.topP > 0 ? String(p.topP) : '',
    vision: draft.value.visionModels.includes(m),
    video: draft.value.videoModels.includes(m),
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
  /* 采样参数:留空 = 跟随全局;越界值当场报错,不静默清零 */
  const rawTemp = modelEditDraft.value.temp.trim();
  const rawTopP = modelEditDraft.value.topP.trim();
  let temp = PARAM_INHERIT;
  let topP = PARAM_INHERIT;
  if (rawTemp) {
    const v = Number(rawTemp);
    if (!Number.isFinite(v) || v < 0 || v > 2) {
      modelEditErr.value = 'temperature 需在 0~2 之间(留空 = 跟随全局)';
      return;
    }
    temp = v;
  }
  if (rawTopP) {
    const v = Number(rawTopP);
    if (!Number.isFinite(v) || !(v > 0 && v <= 1)) {
      modelEditErr.value = 'top_p 需大于 0 且不超过 1(留空 = 跟随全局)';
      return;
    }
    topP = v;
  }
  const models = draft.value.models.map((x) => (x === origin ? name : x));
  const visionModels = draft.value.visionModels.filter((x) => x !== origin);
  if (modelEditDraft.value.vision) visionModels.push(name);
  const videoModels = draft.value.videoModels.filter((x) => x !== origin);
  if (modelEditDraft.value.video) videoModels.push(name);
  const map: ModelContexts = { ...(draft.value.modelContexts || {}) };
  delete map[origin];
  if (input || output) map[name] = { input, output };
  const params: ModelParams = { ...(draft.value.modelParams || {}) };
  delete params[origin];
  if (temp !== PARAM_INHERIT || topP !== PARAM_INHERIT) params[name] = { temperature: temp, topP };
  let next: Settings = { ...draft.value, models, visionModels, videoModels, modelContexts: map, modelParams: params };
  if (draft.value.defaultModel === origin) next = { ...next, defaultModel: name };
  if (draft.value.titleModel === origin) next = { ...next, titleModel: name };
  /* 读图模型跟随改名;取消图片标记则清空(它必须真能看图) */
  let helper = draft.value.visionHelperModel;
  if (helper === origin) helper = modelEditDraft.value.vision ? name : '';
  if (helper && !visionModels.includes(helper)) helper = '';
  next = { ...next, visionHelperModel: helper };
  /* 视频代看模型同规则:跟随改名,取消视频标记则清空 */
  let videoHelper = draft.value.videoHelperModel;
  if (videoHelper === origin) videoHelper = modelEditDraft.value.video ? name : '';
  if (videoHelper && !videoModels.includes(videoHelper)) videoHelper = '';
  next = { ...next, videoHelperModel: videoHelper };
  draft.value = next;
  props.onSave(next);
  markSaving();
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

/** 表格里展示的温度:已单独设置 → 数值,未设置 → 「全局」 */
const temperatureLabel = (m: string): string => {
  const t = paramOf(m, draft.value.modelParams).temperature;
  return t >= 0 ? t.toFixed(1) : '全局';
};

/** 表格里展示的 top_p:已单独设置 → 数值,未设置 → 「全局」 */
const topPLabel = (m: string): string => {
  const p = paramOf(m, draft.value.modelParams).topP;
  return p > 0 ? p.toFixed(2) : '全局';
};

const temperatureHint = (m: string): string => {
  const t = paramOf(m, draft.value.modelParams).temperature;
  return t >= 0
    ? `已单独设置:temperature ${t}`
    : `未单独设置:跟随全局 temperature ${draft.value.temperature.toFixed(1)}`;
};

const topPHint = (m: string): string => {
  const p = paramOf(m, draft.value.modelParams).topP;
  return p > 0
    ? `已单独设置:top_p ${p}`
    : `未单独设置:跟随全局 top_p ${draft.value.topP.toFixed(2)}`;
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
  props.onSave(next);
  markSaving();
};

const removeModel = (m: string) => {
  const models = draft.value.models.filter((x) => x !== m);
  const visionModels = draft.value.visionModels.filter((x) => x !== m);
  const videoModels = draft.value.videoModels.filter((x) => x !== m);
  const modelContexts: ModelContexts = { ...(draft.value.modelContexts || {}) };
  delete modelContexts[m];
  const modelParams: ModelParams = { ...(draft.value.modelParams || {}) };
  delete modelParams[m];
  let next: Settings = { ...draft.value, models, visionModels, videoModels, modelContexts, modelParams };
  if (draft.value.visionHelperModel === m) next = { ...next, visionHelperModel: '' };
  if (draft.value.videoHelperModel === m) next = { ...next, videoHelperModel: '' };
  if (draft.value.defaultModel === m) next = { ...next, defaultModel: models.length ? models[0] : '' };
  draft.value = next;
  props.onSave(next);
  markSaving();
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
    const msg = e instanceof Error ? e.message : String(e);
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
  await props.onSave(next);
  markSaving();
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
  await props.onSave(next);
  markSaving();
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
  await props.onSave(next);
  markSaving();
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
  await props.onSave(next);
  markSaving();
  await reconnectMCP();
};

/** 搜索密钥:只走 DeepSeek 官方接口(无需服务地址);每次工具调用时读取,改动即时生效(无需重连) */
const updateBuiltinSearchField = (value: string) => {
  const v = value.trim();
  if (draft.value.searchAPIKey === v) return;
  const next = { ...draft.value, searchAPIKey: v };
  draft.value = next;
  props.onSave(next);
  markSaving();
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
    skillError.value = e instanceof Error ? e.message : String(e);
  }
};

const addSkillDir = async (dir: string) => {
  const d = dir.trim();
  if (!d) return;
  if (draft.value.skillDirs.includes(d)) return;
  const next = { ...draft.value, skillDirs: [...draft.value.skillDirs, d] };
  draft.value = next;
  props.onSave(next);
  markSaving();
  newSkillDir.value = '';
  await loadSkills();
};

const removeSkillDir = async (d: string) => {
  const next = { ...draft.value, skillDirs: draft.value.skillDirs.filter((x) => x !== d) };
  draft.value = next;
  props.onSave(next);
  markSaving();
  await loadSkills();
};

const browseSkillDir = async () => {
  const dir = await props.onBrowseFolder();
  if (dir) await addSkillDir(dir);
};

/** 技能启用/停用:写入 disabledSkills 并重扫(Go 端按该列表过滤注入) */
const toggleSkill = (name: string, on: boolean) => {
  const disabled = on
    ? draft.value.disabledSkills.filter((x) => x !== name)
    : draft.value.disabledSkills.includes(name)
      ? draft.value.disabledSkills
      : [...draft.value.disabledSkills, name];
  const next = { ...draft.value, disabledSkills: disabled };
  draft.value = next;
  props.onSave(next);
  markSaving();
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
  props.onSave(next);
  markSaving();
};

/** 单工具权限覆盖(auto/ask;清除时回退全局) */
const setToolPerm = (name: string, v: 'auto' | 'ask') => {
  const perms = { ...draft.value.toolPermissions, [name]: v };
  const next = { ...draft.value, toolPermissions: perms };
  draft.value = next;
  props.onSave(next);
  markSaving();
};

/* MCP 连接统计(服务器启停/连接的唯一入口是「MCP」分区) */
const connectedCount = computed(
  () =>
    draft.value.mcpServers.filter(
      (s) => s.enabled && mcpList.value.some((x) => x.name === s.name && x.status === 'connected')
    ).length
);

/* ================= 自定义快捷键 ================= */

const renderSc = (sc: ShortcutConfig): string => {
  const parts: string[] = [];
  if (sc.ctrl) parts.push('Ctrl');
  if (sc.alt) parts.push('Alt');
  if (sc.shift) parts.push('Shift');
  if (sc.meta) parts.push('Cmd');
  parts.push(codeLabel(sc.code));
  return parts.join(' + ');
};
const scParts = computed(() => renderSc(draft.value.settingsShortcut).split(' + '));

const startRecord = () => {
  if (recording.value) return;
  recording.value = true;
  recText.value = '按下新快捷键…';
};

const cancelRecord = () => {
  recording.value = false;
  recText.value = null;
};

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
  <div v-if="open" class="overlay" @click="onClose">
    <div class="dialog settings-dialog" @click.stop>
      <div class="settings-head">
        <span class="settings-title">
          <span class="mono">SETTINGS</span>设置
        </span>
        <button class="icon-btn" aria-label="关闭设置" @click="onClose">
          <CloseIcon />
        </button>
      </div>

      <div class="settings-body">
        <div class="settings-tabs" role="tablist" aria-label="设置导航">
          <button
            v-for="t in SET_TABS"
            :key="t.key"
            role="tab"
            :aria-selected="activeTab === t.key"
            class="set-tab"
            :class="{ active: activeTab === t.key }"
            @click="scrollToSection(t.key)"
          >
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
              <template v-if="t.key === 'appearance'"><rect x="3" y="3" width="18" height="18" rx="2" /><path d="M3 9h18M9 3v18" /></template>
              <template v-else-if="t.key === 'models'"><rect x="4" y="7" width="16" height="10" rx="2" /><path d="M8 21h8M12 17v4" /></template>
              <template v-else-if="t.key === 'mcp'"><rect x="3" y="4" width="18" height="6" rx="1.5" /><rect x="3" y="14" width="18" height="6" rx="1.5" /><path d="M7 7h.01M7 17h.01" /></template>
              <template v-else-if="t.key === 'skills'"><path d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" /></template>
              <template v-else-if="t.key === 'prompts'"><path d="M8 3h8l4 4v14H4V3h4Z" /><path d="M8 10h8M8 14h6" /></template>
              <template v-else><path d="M14.5 6.5a4.2 4.2 0 1 1 3 7.2l-9.5 9.5a2.1 2.1 0 0 1-3-3l9.5-9.5a4.2 4.2 0 0 1 0-4.2Z" /><path d="m14.5 6.5 3-3" /></template>
            </svg>
            {{ t.label }}
            <span v-if="t.key === 'mcp' && draft.mcpServers.length > 0" class="nav-count">{{ draft.mcpServers.length }}</span>
          </button>
        </div>

        <!-- 一次性反馈浮层(测试连接结果等):浮在内容之上,数秒后自动消失 -->
        <div v-if="setToast" class="set-toast" :class="{ err: setToast.ok === false }" role="status">
          {{ setToast.text }}
        </div>

        <div ref="contentEl" class="settings-content" @scroll.passive="onContentScroll">
          <!-- ===== 基本 ===== -->
          <section id="set-sec-appearance" class="set-section">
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
                <div class="setting-label">
                  回复语言<small>注入系统提示词,强制模型使用该语言回复</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    class="qs-input"
                    style="width: 140px"
                    :value="draft.language ?? '中文'"
                    @input="set('language', ($event.target as HTMLInputElement).value.trim() || '中文')"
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
                    @input="set('notifyVolume', Number(($event.target as HTMLInputElement).value))"
                    aria-label="提示音响度"
                  />
                  <span class="slider-val">{{ Math.round(draft.notifyVolume) }}%</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  异常中断自动继续<small>回复疑似被截断或网络故障中断时,自动判断并续跑任务</small>
                </div>
                <div class="setting-ctrl">
                  <label class="switch" :title="draft.autoContinue ? '点击关闭' : '点击开启'">
                    <input
                      type="checkbox"
                      :checked="draft.autoContinue"
                      @change="set('autoContinue', ($event.target as HTMLInputElement).checked)"
                      aria-label="异常中断自动继续"
                    />
                    <span></span>
                  </label>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  后续推荐<small>回复正常结束后,用当前对话模型(关闭思考)推荐几条你接下来可能发送的内容,点击即可直接发送</small>
                </div>
                <div class="setting-ctrl">
                  <label class="switch" :title="draft.followupSuggest ? '点击关闭' : '点击开启'">
                    <input
                      type="checkbox"
                      :checked="draft.followupSuggest"
                      @change="set('followupSuggest', ($event.target as HTMLInputElement).checked)"
                      aria-label="后续推荐"
                    />
                    <span></span>
                  </label>
                </div>
              </div>
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">03</span>
                <span class="section-title">快捷键</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  自定义快捷键<small>点击右侧按键后按下新组合键 · 触发:打开/关闭设置</small>
                </div>
                <div class="setting-ctrl">
                  <button
                    type="button"
                    class="kbd-rec"
                    :class="{ rec: recording }"
                    title="点击录制"
                    aria-label="录制自定义快捷键"
                    @click="startRecord"
                  >
                    <span v-if="recording && recText" class="rec-txt" :style="recText.startsWith('与') ? { color: 'var(--error)' } : undefined">{{ recText }}</span>
                    <template v-else>
                      <template v-for="(p, i) in scParts" :key="i">
                        <span v-if="i" class="hint">+</span>
                        <span class="kbd">{{ p }}</span>
                      </template>
                    </template>
                  </button>
                  <button
                    type="button"
                    class="icon-btn"
                    title="恢复默认(Ctrl+Alt+K)"
                    aria-label="恢复默认快捷键"
                    @click="() => { set('settingsShortcut', { ...DEFAULT_SC }); cancelRecord(); }"
                  >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="14" height="14">
                      <path d="M3 12a9 9 0 1 0 2.7-6.5M3 4v4h4" />
                    </svg>
                  </button>
                </div>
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
            </div>
          </section>

          <!-- ===== 模型 ===== -->
          <section id="set-sec-models" class="set-section">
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
                    @input="set('apiServer', ($event.target as HTMLInputElement).value)"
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
                      @input="set('apiKey', ($event.target as HTMLInputElement).value)"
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
              <div class="section-desc">新会话默认使用下方「默认对话模型」,可在输入区随时切换;上下文上限按模型单独设置。</div>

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
                  <div v-if="modelComboOpen" class="mm-combo-mask" @click="modelComboOpen = false"></div>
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
                  <span class="mt-col-num">temperature</span>
                  <span class="mt-col-num">top_p</span>
                  <span class="mt-col-vision">图片</span>
                  <span class="mt-col-video">视频</span>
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
                  <span class="mt-col-num mt-val" :title="temperatureHint(m)">{{ temperatureLabel(m) }}</span>
                  <span class="mt-col-num mt-val" :title="topPHint(m)">{{ topPLabel(m) }}</span>
                  <span
                    class="mt-col-vision mt-val"
                    :title="draft.visionModels.includes(m) ? '已标记:该模型支持图片输入' : '未标记:该模型不支持图片输入'"
                  >{{ draft.visionModels.includes(m) ? '✓' : '—' }}</span>
                  <span
                    class="mt-col-video mt-val"
                    :title="draft.videoModels.includes(m) ? '已标记:该模型支持视频输入' : '未标记:该模型不支持视频输入'"
                  >{{ draft.videoModels.includes(m) ? '✓' : '—' }}</span>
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
                列表只用于查看与切换;点击「编辑」修改模型名称、输入上下文、输出上限、生成参数(temperature / top_p)与图片支持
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
                  视频代看模型<small>当前模型不支持视频输入时,由它代看视频;候选限「支持视频输入」的模型</small>
                </div>
                <div class="setting-ctrl">
                  <select class="qs-input" style="width: 220px" :value="draft.videoHelperModel" @change="set('videoHelperModel', ($event.target as HTMLSelectElement).value)" aria-label="视频代看模型">
                    <option value="">(未配置:不支持看视频的模型无法读视频)</option>
                    <option v-for="m in draft.videoModels" :key="m" :value="m">{{ m }}</option>
                  </select>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  视频抽帧帧率<small>抽帧/合成视频时每秒取多少帧(0.1~10);越高时序越细,token 越多</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    class="qs-input mono"
                    style="width: 90px"
                    type="number"
                    min="0.1"
                    max="10"
                    step="0.1"
                    :value="draft.videoFps"
                    @change="setVideoFps(($event.target as HTMLInputElement).value)"
                    aria-label="视频抽帧帧率"
                  />
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  ffmpeg 路径<small>抽帧与合成视频依赖 ffmpeg;留空 = 自动在 PATH 中查找</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    class="qs-input mono"
                    style="width: 320px"
                    type="text"
                    placeholder="留空 = 自动探测 PATH 中的 ffmpeg"
                    :value="draft.ffmpegPath"
                    @change="set('ffmpegPath', ($event.target as HTMLInputElement).value)"
                    spellcheck="false"
                    aria-label="ffmpeg 路径"
                  />
                </div>
              </div>
            </div>

            <div class="section">
              <div class="section-head">
                <span class="section-no">05</span>
                <span class="section-title">生成参数</span>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  思考强度<small>新建对话默认的思考强度;对话界面的档位按钮会按所选模型自动适配可选档位,且只对当前对话生效(关不掉思考的模型会退化为「跟随默认」)</small>
                </div>
                <div class="setting-ctrl">
                  <div class="seg" role="radiogroup" aria-label="默认思考强度">
                    <button
                      v-for="o in THINKING_LEVELS"
                      :key="o.value"
                      type="button"
                      :class="{ on: draft.defaultThinking === o.value }"
                      :title="o.label"
                      @click="set('defaultThinking', o.value)"
                    >{{ o.label }}</button>
                  </div>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  temperature<small>越低越稳定,越高越有创造力</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    type="range" min="0" max="200"
                    :value="Math.round(draft.temperature * 100)"
                    @input="set('temperature', Number(($event.target as HTMLInputElement).value) / 100)"
                    aria-label="temperature"
                  />
                  <span class="slider-val">{{ draft.temperature.toFixed(1) }}</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  top_p<small>核采样:按概率累加到该值就删掉后面的候选词(1.00 = 不截断)。只在调低时才发给模型;与 temperature 同时压低会双重收敛,建议二选一</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    type="range" min="5" max="100" step="5"
                    :value="Math.round(draft.topP * 100)"
                    @input="set('topP', Number(($event.target as HTMLInputElement).value) / 100)"
                    aria-label="top_p"
                  />
                  <span class="slider-val">{{ draft.topP.toFixed(2) }}</span>
                </div>
              </div>
              <div class="setting-row">
                <div class="setting-label">
                  压缩阈值<small>上下文占比达到该值后,继续对话将自动压缩旧消息</small>
                </div>
                <div class="setting-ctrl">
                  <input
                    type="range" min="0" max="100"
                    :value="Math.round(draft.compressThreshold)"
                    @input="set('compressThreshold', Number(($event.target as HTMLInputElement).value))"
                    aria-label="压缩阈值"
                  />
                  <span class="slider-val">{{ Math.round(draft.compressThreshold) }}%</span>
                </div>
              </div>
              <div class="setting-row"><div class="setting-label">性能埋点<small>卡顿诊断:记录慢操作/掉帧/长任务/进程资源(不含对话正文);卡顿时按 Ctrl+Alt+P 抓现场</small></div><div class="setting-ctrl"><button class="btn-ghost" @click="openPerfLogDir">打开日志目录</button><label class="switch" :title="draft.disablePerfLog ? '点击开启' : '点击关闭'"><input type="checkbox" :checked="!draft.disablePerfLog" @change="set('disablePerfLog', !($event.target as HTMLInputElement).checked)" aria-label="性能埋点" /><span></span></label></div></div>
              <div class="setting-row"><div class="setting-label">上下文埋点<small>记录每轮上下文占用/压缩/工具回填的量化日志(不含对话正文),写入数据目录 logs,用于诊断压缩效果</small></div><div class="setting-ctrl"><label class="switch" :title="draft.disableCtxLog ? '点击开启' : '点击关闭'"><input type="checkbox" :checked="!draft.disableCtxLog" @change="set('disableCtxLog', !($event.target as HTMLInputElement).checked)" aria-label="上下文埋点" /><span></span></label></div></div>
            </div>
          </section>

          <!-- ===== MCP ===== -->
          <section id="set-sec-mcp" class="set-section">
            <div class="mcp-toolbar">
              <span class="hint">
                已连接 <b style="color: var(--success)">{{ connectedCount }}</b> / {{ draft.mcpServers.length }} 台服务器 · 配置存于 <span class="mono">settings.json</span>
                <span class="auto-scan-note">· 状态自动刷新</span>
              </span>
              <button class="btn-solid" @click="openNewMCP">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" width="13" height="13"><path d="M12 5v14M5 12h14" /></svg>
                创建 MCP 服务器
              </button>
            </div>

            <div v-if="mcpError" class="hint" style="color: var(--error); margin: 0 0 8px">{{ mcpError }}</div>

            <!-- 内置 server:进程内运行,无需安装(可关闭) -->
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
            <p class="hint" style="margin-top: 10px">MCP(Model Context Protocol)让 Felix 可以调用外部工具与数据源。新增服务器后立即连接;每行的开关就是唯一的启停入口——开启即代表该 MCP 的工具对模型可见。</p>
          </section>

          <!-- ===== 技能 ===== -->
          <section id="set-sec-skills" class="set-section">
            <div class="mcp-toolbar">
              <span class="hint">技能为可复用的对话能力,按来源分组管理。目录下每个子目录的 <code>SKILL.md</code> 会被扫描,新增/删除后自动更新。</span>
              <button class="btn-outline" @click="() => { if (defaultSkillDir) onOpenDir(defaultSkillDir); }">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="13" height="13"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" /></svg>
                打开技能目录
              </button>
            </div>

            <!-- 目录管理 -->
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

            <!-- 技能列表(行卡片 + 开关) -->
            <div v-if="(skills || []).length === 0" class="mcp-empty" style="margin-top: 12px">未扫描到技能</div>
            <div v-else style="margin-top: 14px">
              <div v-for="s in skills" :key="s.name" class="skill-row">
                <span class="skill-icon">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                    <path v-if="s.source === 'workspace'" d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
                    <path v-else d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" />
                  </svg>
                </span>
                <div class="skill-main">
                  <span class="skill-name">{{ s.name }}</span>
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
          </section>

          <!-- ===== 工具 ===== -->
          <section id="set-sec-tools" class="set-section">
            <div class="section-desc" style="margin-bottom: 8px">控制 Felix 可以调用的工具,以及每次调用时的授权方式。</div>

            <!-- 01 统一审批 -->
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

            <!-- 02 内置工具 -->
            <div class="group-head">
              <span class="section-no">02</span>
              <span class="group-title">内置工具</span>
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
                :value="t.alwaysAsk ? 'ask' : draft.toolPermissions[t.name] || 'auto'"
                :disabled="!!t.readOnly || !!t.alwaysAsk"
                :title="t.readOnly ? '只读工具默认放行' : t.alwaysAsk ? 'yolo 下低危命令放行,高危命令仍需确认;其余模式一律确认' : '自动允许 / 询问'"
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
          </section>

          <!-- ===== 提示词 ===== -->
          <section id="set-sec-prompts" class="set-section">
            <div class="section-desc" style="margin-bottom: 8px">
              系统内置提示词(身份、记忆约定、探索纪律、判定与摘要指令、内置工具描述)都可以自行编辑;
              保存后写入用户目录,「重置为默认」即可恢复出厂内容。
            </div>
            <PromptsPanel
              :onList="onListPrompts"
              :onSave="onSavePrompt"
              :onReset="onResetPrompt"
              :onPreview="onPreviewPrompt"
              :onOpenDir="onOpenDir"
              :promptDir="promptDir"
            />
          </section>
        </div>
      </div>

      <div class="settings-foot">
        <span class="hint" id="settings-save-state">{{ saveState }}</span>
      </div>
    </div>

    <!-- 创建 / 编辑 MCP 服务器弹窗 -->
    <div v-if="mcpModalOpen" class="overlay" style="z-index: 95" @click="mcpModalOpen = false">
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
    <div v-if="modelEditOpen" class="overlay" style="z-index: 95" @click="closeEditModel">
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
            <div class="dlg-label"><span class="section-no">03</span>生成参数</div>
            <div class="model-edit-row">
              <label class="dlg-label sub" for="model-edit-temp">temperature</label>
              <input
                id="model-edit-temp"
                class="qs-input mono"
                type="text"
                :placeholder="`留空 = 跟随全局(${draft.temperature.toFixed(1)})`"
                v-model="modelEditDraft.temp"
                spellcheck="false"
              />
            </div>
            <div class="model-edit-row">
              <label class="dlg-label sub" for="model-edit-topp">top_p</label>
              <input
                id="model-edit-topp"
                class="qs-input mono"
                type="text"
                :placeholder="`留空 = 跟随全局(${draft.topP.toFixed(2)})`"
                v-model="modelEditDraft.topP"
                spellcheck="false"
              />
            </div>
            <div class="dlg-label sub" style="margin-top: 6px">
              temperature 0~2、top_p 大于 0 且不超过 1;留空表示跟随设置里的全局值。两者同时压低是双重收敛,建议只调一个(代码场景:temperature 0、top_p 留空)
            </div>
          </div>
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">04</span>图片输入</div>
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
          <div class="dlg-section">
            <div class="dlg-label"><span class="section-no">05</span>视频输入</div>
            <div class="approval-row" style="margin-bottom: 0">
              <div class="approval-main">
                <span class="approval-name">支持视频输入</span>
                <span class="approval-desc">开启后,发送视频附件时直接以视频消息投递给该模型(需服务端支持 video_url)</span>
              </div>
              <label class="switch" title="点击切换">
                <input type="checkbox" v-model="modelEditDraft.video" aria-label="支持视频输入" />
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
