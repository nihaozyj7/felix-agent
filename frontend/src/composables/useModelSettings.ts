import { computed, nextTick, ref } from 'vue';
import type { Settings, ThinkingLevel } from '../types';
import { builtinContextLimit, fmtTokens, parseTokenCount } from '../utils/context';
import type { ModelContexts } from '../utils/context';
import { errText } from '../utils/format';

/**
 * 设置 →「模型」标签页的业务逻辑(从 SettingsModal.vue 抽出):
 * 模型列表的增删改、上下文/输出上限/图片支持、各角色模型(默认/标题/读图/协同/压缩/Loop)的选择、
 * 添加模型时的可输入下拉(拉取 API /models 候选)以及模型编辑弹层的校验与引用同步。
 *
 * 草稿由设置弹层持有(不可变更新):这里只读 `draft()` 取当前草稿,
 * 每次修改算出新对象后经 `commit(next, mode)` 交回弹层落盘
 * (`now` = 立即落盘,`debounce` = 文本/滑杆的去抖落盘)。
 */

export type ModelRole = 'default' | 'title' | 'visionHelper' | 'compact' | 'loop' | 'collab';
/** 落盘方式:now = 一次交互立即写;debounce = 文本/滑杆输入的去抖写 */
export type CommitMode = 'now' | 'debounce';

export interface UseModelSettingsOptions {
  /** 当前设置草稿(不可变替换,调用时读取最新值) */
  draft: () => Settings;
  /** 提交新草稿并落盘 */
  commit: (next: Settings, mode: CommitMode) => void;
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>;
  /** 轻量浮层提示(测试连接等一次性反馈) */
  showToast: (text: string, ok?: boolean | null) => void;
}

export function useModelSettings(opts: UseModelSettingsOptions) {
  const cur = () => opts.draft();
  const commit = (next: Settings, mode: CommitMode = 'now') => opts.commit(next, mode);

  /** 读某模型的上下文配置(未设置返回 0) */
  const ctxOf = (m: string): { input: number; output: number } => {
    const mc = (cur().modelContexts || {})[m];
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
      vision: cur().visionModels.includes(m),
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
    const d = cur();
    const origin = modelEditName.value;
    const name = modelEditDraft.value.name.trim();
    if (!origin) return;
    if (!name) {
      modelEditErr.value = '模型名称不能为空';
      return;
    }
    if (name !== origin && d.models.includes(name)) {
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
    const models = d.models.map((x) => (x === origin ? name : x));
    const visionModels = d.visionModels.filter((x) => x !== origin);
    if (modelEditDraft.value.vision) visionModels.push(name);
    const map: ModelContexts = { ...(d.modelContexts || {}) };
    delete map[origin];
    if (input || output) map[name] = { input, output };
    let next: Settings = { ...d, models, visionModels, modelContexts: map };
    if (d.defaultModel === origin) next = { ...next, defaultModel: name };
    if (d.titleModel === origin) next = { ...next, titleModel: name };
    /* 读图模型跟随改名;取消图片标记则清空(它必须真能看图) */
    let helper = d.visionHelperModel;
    if (helper === origin) helper = modelEditDraft.value.vision ? name : '';
    if (helper && !visionModels.includes(helper)) helper = '';
    next = { ...next, visionHelperModel: helper };
    /* 压缩模型跟随改名;改名后不在模型列表里就清空(后端也会拒绝不存在的模型) */
    let compact = d.compactModel;
    if (compact === origin) compact = name;
    if (compact && !models.includes(compact)) compact = '';
    next = { ...next, compactModel: compact };
    let verifier = d.loopModel;
    if (verifier === origin) verifier = name;
    if (verifier && !models.includes(verifier)) verifier = '';
    next = { ...next, loopModel: verifier };
    /* 协同 agent 模型跟随改名;改名后不在模型列表里就清空(后端也会拒绝不存在的模型) */
    let collab = d.collabModel;
    if (collab === origin) collab = name;
    if (collab && !models.includes(collab)) collab = '';
    next = { ...next, collabModel: collab };
    commit(next);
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
    const d = cur();
    const name = m.trim();
    if (!name || d.models.includes(name)) return;
    const models = [...d.models, name];
    let next: Settings = { ...d, models };
    if (!d.defaultModel) next = { ...next, defaultModel: name };
    /* 输入上下文按内置模型表自动带出(可再改);表内未收录则留空 */
    const auto = builtinContextLimit(name) ?? 0;
    if (auto > 0) {
      next = {
        ...next,
        modelContexts: { ...(next.modelContexts || {}), [name]: { input: auto, output: ctxOf(name).output } },
      };
    }
    commit(next);
  };

  const removeModel = (m: string) => {
    const d = cur();
    const models = d.models.filter((x) => x !== m);
    const visionModels = d.visionModels.filter((x) => x !== m);
    const modelContexts: ModelContexts = { ...(d.modelContexts || {}) };
    delete modelContexts[m];
    let next: Settings = { ...d, models, visionModels, modelContexts };
    if (d.visionHelperModel === m) next = { ...next, visionHelperModel: '' };
    if (d.compactModel === m) next = { ...next, compactModel: '' };
    if (d.loopModel === m) next = { ...next, loopModel: '' };
    if (d.collabModel === m) next = { ...next, collabModel: '' };
    if (d.defaultModel === m) next = { ...next, defaultModel: models.length ? models[0] : '' };
    commit(next);
  };

  const selectModel = (role: ModelRole, model: string, level: ThinkingLevel) => {
    const d = cur();
    /* 协同 Agent 的「跟随当前对话」是模型与思考强度一起跟随:选空模型时思考强度一并清空
     * (其余角色空模型只表示回退模型,思考强度仍保留各自的值)。 */
    const next =
      role === 'collab' && !model
        ? { ...d, collabModel: '', collabThinking: '' as const }
        : { ...d, [`${role}Model`]: model, [`${role}Thinking`]: level };
    commit(next);
  };

  const loadModelCaps = async (name: string) => (await window.go?.main?.App?.ThinkingCaps?.(name)) ?? null;

  /* ---- 添加模型:展开行 + 可输入下拉(点击/聚焦从 API 拉取 /models 候选) ---- */
  const fetching = ref(false);
  /** 可添加的模型候选(API /models 拉取结果,null = 尚未拉取) */
  const candidates = ref<string[] | null>(null);
  const fetchError = ref<string | null>(null);
  const testing = ref(false);
  const addingModel = ref(false);
  const modelNameInput = ref('');
  const modelComboOpen = ref(false);
  const modelNameRef = ref<HTMLInputElement | null>(null);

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
    return !!name && !cur().models.includes(name);
  });

  /** 候选列表:按输入过滤,已添加的排在后面且置灰 */
  const modelSuggestions = computed(() => {
    const q = modelNameInput.value.trim().toLowerCase();
    const list = candidates.value ?? [];
    const filtered = q ? list.filter((m) => m.toLowerCase().includes(q)) : list;
    const fresh = filtered.filter((m) => !cur().models.includes(m));
    const added = filtered.filter((m) => cur().models.includes(m));
    return [...fresh, ...added].slice(0, 200);
  });

  const confirmAddModel = () => {
    if (!canAddModel.value) return;
    addModel(modelNameInput.value);
    cancelAddModel();
  };

  const fetchModels = async (asTest = false) => {
    const d = cur();
    fetching.value = true;
    fetchError.value = null;
    if (asTest) testing.value = true;
    try {
      const list = await opts.onFetchModels(d.apiServer.trim(), d.apiKey.trim());
      candidates.value = list;
      if (asTest) opts.showToast(`连接成功 · ${list.length} 个模型`, true);
    } catch (e) {
      const msg = errText(e);
      fetchError.value = msg;
      candidates.value = null;
      if (asTest) opts.showToast(`连接失败:${msg}`, false);
    } finally {
      fetching.value = false;
      testing.value = false;
    }
  };

  return {
    ctxOf,
    modelEditOpen,
    modelEditName,
    modelEditDraft,
    modelEditErr,
    openEditModel,
    closeEditModel,
    saveModelEdit,
    modelCtxLabel,
    outputLabel,
    modelCtxHint,
    addModel,
    removeModel,
    selectModel,
    loadModelCaps,
    fetching,
    candidates,
    fetchError,
    testing,
    addingModel,
    modelNameInput,
    modelComboOpen,
    modelNameRef,
    openAddModel,
    cancelAddModel,
    openModelCombo,
    pickModelName,
    canAddModel,
    modelSuggestions,
    confirmAddModel,
    fetchModels,
  };
}
