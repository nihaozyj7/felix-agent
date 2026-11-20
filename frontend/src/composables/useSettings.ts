import { ref } from 'vue';
import type { Settings } from '../types';
import { SOUND_STYLES } from '../utils/notification';
import type { ModelContexts } from '../utils/context';
import type { ModelParams } from '../utils/sampling';
import { PARAM_INHERIT } from '../utils/sampling';
import { readThemeMirror, writeThemeMirror } from '../utils/theme';

/**
 * 设置状态与持久化 composable(从 App.vue 抽出的第 1 块):
 *
 * - `settings` 启动先用主题镜像兜底(后端 UI 状态优先),再由 Go `GetConfig` 回填
 * - `persistSettings` 归一化后写内存 + 主题镜像 + Go `SaveConfig`(静默)
 * - `normalizeSettings` 独立导出,供其它调用点(如启动加载)复用
 */

/** 合法的提示音风格 key(用于旧数据兜底) */
const SOUND_STYLE_KEYS: string[] = SOUND_STYLES.map((s) => s.key);

export const DEFAULT_SETTINGS: Settings = {
  apiServer: 'https://api.deepseek.com/v1',
  apiKey: '',
  defaultModel: '',
  titleModel: '',
  models: [],
  visionModels: [],
  visionHelperModel: '',
  videoModels: [],
  videoHelperModel: '',
  ffmpegPath: '',
  videoFps: 2,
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
  topP: 1,
  modelContexts: {},
  modelParams: {},
  compressThreshold: 70,
  disableCtxLog: false,
  disablePerfLog: false,
  permissionMode: 'auto',
  toolPermissions: {},
  disabledTools: [],
  disabledSkills: [],
  mcpServers: [],
  skillDirs: [],
  searchAPIKey: '',
  disableBuiltinSearch: false,
  notifySound: false,
  notifySoundStyle: 'classic',
  notifyVolume: 100,
  autoContinue: true,
  followupSuggest: true,
  autoApproveDefault: false,
};

/** 兜底补全设置,防止旧数据缺字段 */
export function normalizeSettings(cfg: Partial<Settings> | null | undefined): Settings {
  const base: Settings = { ...DEFAULT_SETTINGS, ...(cfg || {}) };
  if (!base.models) base.models = [];
  /* 过滤空/空白模型名:历史数据或异常写入可能残留空字符串,导致下拉框出现空白选项 */
  base.models = base.models.filter((m) => typeof m === 'string' && m.trim() !== '');
  /* 图片输入模型列表:兜底缺字段,并只保留 models 中实际存在的项 */
  if (!Array.isArray(base.visionModels)) base.visionModels = [];
  base.visionModels = base.visionModels.filter((m) => typeof m === 'string' && base.models.includes(m));
  /* 读图模型必须仍支持图片输入,否则清空(Go 侧 normalizeVisionHelper 同规则) */
  if (typeof base.visionHelperModel !== 'string') base.visionHelperModel = '';
  if (!base.visionModels.includes(base.visionHelperModel)) base.visionHelperModel = '';
  /* 视频输入模型列表与视频代看模型:与图片同规则(Go 侧 normalizeVideoModels/normalizeVideoHelper) */
  if (!Array.isArray(base.videoModels)) base.videoModels = [];
  base.videoModels = base.videoModels.filter((m) => typeof m === 'string' && base.models.includes(m));
  if (typeof base.videoHelperModel !== 'string') base.videoHelperModel = '';
  if (!base.videoModels.includes(base.videoHelperModel)) base.videoHelperModel = '';
  if (typeof base.ffmpegPath !== 'string') base.ffmpegPath = '';
  /* 抽帧帧率:0.1~10(与 MiMo video_url.fps 同口径),非法值回退默认 2 */
  if (typeof base.videoFps !== 'number' || !(base.videoFps >= 0.1 && base.videoFps <= 10)) base.videoFps = 2;
  if (base.theme !== 'light') base.theme = 'dark';
  if (!base.apiServer) base.apiServer = DEFAULT_SETTINGS.apiServer;
  if (base.defaultModel && !base.models.includes(base.defaultModel)) base.defaultModel = '';
  if (base.titleModel && !base.models.includes(base.titleModel)) base.titleModel = '';
  if (base.startMode !== 'last') base.startMode = 'new';
  if (typeof base.notifySound !== 'boolean') base.notifySound = false;
  if (!SOUND_STYLE_KEYS.includes(base.notifySoundStyle)) base.notifySoundStyle = 'classic';
  /* 提示音响度:20~150 之间有效(0 = 旧数据缺字段,回退标准音量 100,与 Go 侧同规则) */
  if (typeof base.notifyVolume !== 'number' || base.notifyVolume < 20 || base.notifyVolume > 150) base.notifyVolume = 100;
  if (typeof base.autoContinue !== 'boolean') base.autoContinue = true;
  if (typeof base.followupSuggest !== 'boolean') base.followupSuggest = true;
  if (typeof base.autoApproveDefault !== 'boolean') base.autoApproveDefault = false;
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
  /* top_p 合法区间 (0,1]:0 会把候选池删空,越界回退默认 1.0(不截断,与 Go 侧同规则) */
  if (typeof base.topP !== 'number' || !(base.topP > 0 && base.topP <= 1)) base.topP = 1;
  /* 按模型上下文:只保留 models 中存在的模型;输入 <1024、输出 <1 视为未设置 */
  {
    const src = (base.modelContexts || {}) as Record<string, { input?: number; output?: number }>;
    const next: ModelContexts = {};
    for (const [name, mc] of Object.entries(src)) {
      if (!base.models.includes(name) || !mc) continue;
      const input = typeof mc.input === 'number' && mc.input >= 1024 ? Math.round(mc.input) : 0;
      const output = typeof mc.output === 'number' && mc.output > 0 ? Math.round(mc.output) : 0;
      if (!input && !output) continue;
      next[name] = { input, output };
    }
    base.modelContexts = next;
  }
  /* 按模型采样参数:只保留 models 中存在的模型;越界值回退「跟随全局」(-1),两项都跟随则删掉条目(与 Go 侧 normalizeModelParams 同规则) */
  {
    const src = (base.modelParams || {}) as Record<string, { temperature?: number; topP?: number }>;
    const next: ModelParams = {};
    for (const [name, mp] of Object.entries(src)) {
      if (!base.models.includes(name) || !mp) continue;
      const t =
        typeof mp.temperature === 'number' && mp.temperature >= 0 && mp.temperature <= 2
          ? mp.temperature
          : PARAM_INHERIT;
      const p = typeof mp.topP === 'number' && mp.topP > 0 && mp.topP <= 1 ? mp.topP : PARAM_INHERIT;
      if (t === PARAM_INHERIT && p === PARAM_INHERIT) continue;
      next[name] = { temperature: t, topP: p };
    }
    base.modelParams = next;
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
  /* 内置 MCP(DeepSeek 网页搜索):密钥兜底为空串,开关兜底为布尔 */
  if (typeof base.searchAPIKey !== 'string') base.searchAPIKey = '';
  if (typeof base.disableBuiltinSearch !== 'boolean') base.disableBuiltinSearch = false;
  /* 上下文埋点:默认开启(零值 false = 未关闭) */
  if (typeof base.disableCtxLog !== 'boolean') base.disableCtxLog = false;
  /* 性能埋点:默认开启(同上下文埋点) */
  if (typeof base.disablePerfLog !== 'boolean') base.disablePerfLog = false;
  return base;
}

/* 初始 theme 从主题镜像读取(后端 UI 状态优先,回退 localStorage 的 wrc-theme;
 * index.html 内联脚本用同一份镜像预设 data-theme),避免首帧用默认 dark 覆盖
 * 已预设的浅色主题、造成二次闪烁;真实值随后由 GetConfig 回填。 */
export function readInitialSettings(): Settings {
  const mirror = readThemeMirror();
  return { ...DEFAULT_SETTINGS, theme: mirror ?? DEFAULT_SETTINGS.theme };
}

export interface UseSettingsOptions {
  /** 保存失败时的提示回调(默认静默) */
  onSaveError?: (msg: string) => void;
}

export function useSettings(opts: UseSettingsOptions = {}) {
  const settings = ref<Settings>(readInitialSettings());
  /** 设置弹窗开关 */
  const settingsOpen = ref(false);
  /** 是否已从 Go GetConfig 加载完成(控制依赖设置的 watch 是否启动) */
  const settingsLoaded = ref(false);

  /* ---------- 设置保存(变更即持久化,静默) ----------
   * 返回 Promise:调用方若紧接着要让后端「按新设置」做动作(如切 MCP 启用后立即重连),
   * 必须等落盘完成,否则后端读到的还是旧设置。 */
  const persistSettings = async (data: Settings): Promise<void> => {
    const normalized = normalizeSettings(data);
    settings.value = normalized;
    /* 主题镜像(UI 状态存储 + localStorage 首帧防闪镜像) */
    writeThemeMirror(normalized.theme);
    const go = window.go;
    if (go?.main?.App?.SaveConfig) {
      try {
        await go.main.App.SaveConfig(normalized);
      } catch {
        opts.onSaveError?.('设置保存失败');
      }
    }
  };

  return { settings, settingsOpen, settingsLoaded, persistSettings };
}
