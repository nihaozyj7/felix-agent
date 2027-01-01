import { ref } from 'vue';
import { normalizeThinking, COLLAB_MAX_AGENTS_CEILING, type Settings } from '../types';
import { SOUND_STYLES } from '../utils/notification';
import type { ModelContexts } from '../utils/context';
import { readThemeMirror, writeThemeMirror } from '../utils/theme';
import { avatarPresets, isAvatarImage } from '../utils/userAvatar';

/**
 * 设置状态与持久化 composable(从 App.vue 抽出的第 1 块):
 *
 * - `settings` 启动先用主题镜像兜底(后端 UI 状态优先),再由 Go `GetConfig` 回填
 * - `persistSettings` 归一化后写内存 + 主题镜像 + Go `SaveConfig`(静默)
 * - `normalizeSettings` 独立导出,供其它调用点(如启动加载)复用
 */

/** 合法的提示音风格 key(用于旧数据兜底) */
const SOUND_STYLE_KEYS: string[] = SOUND_STYLES.map((s) => s.key);

import { loopPresets } from '../loopPresets';

/** 验收等级默认档(第一个预设)。设置界面不再提供等级调节,只在输入框工具栏切换。 */
const DEFAULT_LOOP_LEVEL = loopPresets[0];

export const DEFAULT_SETTINGS: Settings = {
  apiServer: 'https://api.deepseek.com/v1',
  apiKey: '',
  defaultModel: '',
  titleModel: '',
  models: [],
  visionModels: [],
  visionHelperModel: '',
  compactModel: '',
  collabModel: '',
  collabThinking: '',
  loopLevel: DEFAULT_LOOP_LEVEL.level,
  loopRounds: DEFAULT_LOOP_LEVEL.loopRounds,
  loopModel: '',
  theme: 'dark',
  mascotMode: 'dynamic',
  userAvatar: 'smile',
  avatarImage: '',
  fontFamily: 'system',
  startMode: 'new',
  uiFontSize: 14,
  bubbleFontSize: 15,
  sendShortcut: 'enter',
  language: '中文',
  historyLimit: 0,
  settingsShortcut: { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' },
  defaultThinking: 'medium',
  modelContexts: {},
  compressThreshold: 70,
  disableCtxLog: false,
  disablePerfLog: false,
  permissionMode: 'ask',
  disabledTools: [],
  ocrEnabled: false,
  collabMaxAgents: 5,
  disabledSkills: [],
  mcpServers: [],
  skillDirs: [],
  searchAPIKey: '',
  disableBuiltinSearch: false,
  drawBaseURL: '',
  disableDraw: false,
  drawAPIKey: '',
  notifySound: false,
  notifySoundStyle: 'classic',
  notifyVolume: 100,
  /* 遗留字段:自动批准已整体移除(前端不再读写,后端保留字段保证旧 settings.json 往返不丢键) */
  autoApproveDefault: false,
  smoothStream: true,
  keepEmptyGroups: false,
  mobileWebEnabled: false,
  mobileWebToken: '',
  mobileWebPort: 0,
};

/** 兜底补全设置,防止旧数据缺字段 */
export function normalizeSettings(cfg: Partial<Settings> | null | undefined): Settings {
  const base: Settings = { ...DEFAULT_SETTINGS, ...(cfg || {}) };
  if (base.mascotMode !== 'static' && base.mascotMode !== 'off') base.mascotMode = 'dynamic';
  if (!isAvatarImage(base.avatarImage)) base.avatarImage = '';
  if (base.userAvatar === 'custom' ? !base.avatarImage : !avatarPresets.some(p => p.id === base.userAvatar)) {
    base.userAvatar = DEFAULT_SETTINGS.userAvatar;
  }
  if (!base.models) base.models = [];
  /* 过滤空/空白模型名:历史数据或异常写入可能残留空字符串,导致下拉框出现空白选项 */
  base.models = base.models.filter((m) => typeof m === 'string' && m.trim() !== '');
  /* 图片输入模型列表:兜底缺字段,并只保留 models 中实际存在的项 */
  if (!Array.isArray(base.visionModels)) base.visionModels = [];
  base.visionModels = base.visionModels.filter((m) => typeof m === 'string' && base.models.includes(m));
  /* 读图模型必须仍支持图片输入,否则清空(Go 侧 normalizeVisionHelper 同规则) */
  if (typeof base.visionHelperModel !== 'string') base.visionHelperModel = '';
  if (!base.visionModels.includes(base.visionHelperModel)) base.visionHelperModel = '';
  /* 压缩模型必须在 models 内(Go 侧 normalizeCompactModel 同规则);窗口是否够大由后端判定 */
  if (typeof base.compactModel !== 'string') base.compactModel = '';
  /* 验收等级固定为三档；旧版本只按旧轮次数值迁移一次。 */
  if (base.loopLevel === 'fast' && base.loopRounds === 12) base.loopLevel = 'standard';
  if (base.loopLevel === 'fast' && base.loopRounds === 30) base.loopLevel = 'strict';
  if (base.loopLevel !== 'fast' && base.loopLevel !== 'standard' && base.loopLevel !== 'strict') {
    base.loopLevel = base.loopRounds === 12 ? 'standard' : base.loopRounds === 30 ? 'strict' : DEFAULT_LOOP_LEVEL.level;
  }
  const preset = loopPresets.find(p => p.level === base.loopLevel) ?? DEFAULT_LOOP_LEVEL;
  base.loopLevel = preset.level;
  base.loopRounds = preset.loopRounds;
  if (typeof base.loopModel !== 'string') base.loopModel = '';
  if (base.compactModel && !base.models.includes(base.compactModel)) base.compactModel = '';
  if (base.loopModel && !base.models.includes(base.loopModel)) base.loopModel = '';
  /* 协同 agent 模型与思考强度(Go 侧同规则):模型必须在 models 内,思考强度非法回退「跟随主对话」 */
  if (typeof base.collabModel !== 'string') base.collabModel = '';
  if (base.collabModel && !base.models.includes(base.collabModel)) base.collabModel = '';
  base.collabThinking = normalizeThinking(base.collabThinking) ?? '';
  if (base.theme !== 'light') base.theme = 'dark';
  if (!base.apiServer) base.apiServer = DEFAULT_SETTINGS.apiServer;
  if (base.defaultModel && !base.models.includes(base.defaultModel)) base.defaultModel = '';
  if (base.titleModel && !base.models.includes(base.titleModel)) base.titleModel = '';
  if (base.startMode !== 'last') base.startMode = 'new';
  if (typeof base.notifySound !== 'boolean') base.notifySound = false;
  if (!SOUND_STYLE_KEYS.includes(base.notifySoundStyle)) base.notifySoundStyle = 'classic';
  /* 提示音响度:20~150 之间有效(0 = 旧数据缺字段,回退标准音量 100,与 Go 侧同规则) */
  if (typeof base.notifyVolume !== 'number' || base.notifyVolume < 20 || base.notifyVolume > 150) base.notifyVolume = 100;
  if (typeof base.autoApproveDefault !== 'boolean') base.autoApproveDefault = false;
  /* 平滑流式输出:默认开启(缺字段即旧配置,按开启处理) */
  if (typeof base.smoothStream !== 'boolean') base.smoothStream = true;
  /* 保留空分组:默认关闭(旧配置缺字段即关闭,组随最后一个对话消失) */
  if (typeof base.keepEmptyGroups !== 'boolean') base.keepEmptyGroups = false;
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
  /* 生成参数:思考强度(兼容旧布尔值:true→medium, false→off;非法值回退 medium) */
  base.defaultThinking = normalizeThinking(base.defaultThinking as unknown) ?? 'medium';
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
  /* 压缩阈值:0-100(%) */
  if (typeof base.compressThreshold !== 'number' || base.compressThreshold < 0 || base.compressThreshold > 100) {
    base.compressThreshold = 70;
  }
  /* agent 能力字段(对话自身即 agent,无独立 agent 定义) */
  if (base.permissionMode !== 'auto' && base.permissionMode !== 'yolo') base.permissionMode = 'ask';
  if (!base.disabledTools) base.disabledTools = [];
  if (typeof base.ocrEnabled !== 'boolean') base.ocrEnabled = false;
  /* 协同 agent 数上限:0 = 关闭派单;负数/非数字回退默认 5,超过满档收拢到满档(与设置滑杆一致) */
  if (typeof base.collabMaxAgents !== 'number' || !Number.isFinite(base.collabMaxAgents) || base.collabMaxAgents < 0) {
    base.collabMaxAgents = 5;
  } else {
    base.collabMaxAgents = Math.min(COLLAB_MAX_AGENTS_CEILING, Math.floor(base.collabMaxAgents));
  }
  if (!base.disabledSkills) base.disabledSkills = [];
  if (!base.mcpServers) base.mcpServers = [];
  if (!base.skillDirs) base.skillDirs = [];
  /* 内置 MCP(DeepSeek 网页搜索):密钥兜底为空串,开关兜底为布尔 */
  if (typeof base.searchAPIKey !== 'string') base.searchAPIKey = '';
  if (typeof base.disableBuiltinSearch !== 'boolean') base.disableBuiltinSearch = false;
  /* 第三方 MCP(AI 绘图):密钥与地址兜底为空串 */
  if (typeof base.drawBaseURL !== 'string') base.drawBaseURL = '';
  if (typeof base.disableDraw !== 'boolean') base.disableDraw = false;
  if (typeof base.drawAPIKey !== 'string') base.drawAPIKey = '';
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
