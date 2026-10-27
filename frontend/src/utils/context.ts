/**
 * 模型上下文窗口支持表(内部维护)。
 * 键为模型名关键词(小写匹配,模型名包含即命中),值为 token 上限。
 *
 * 用户的权威来源是设置里「模型列表」表格中的「输入上下文」(按模型设置);
 * 本表只在该模型未单独设置时作为自动匹配的兜底,最后再兜到
 * DEFAULT_CONTEXT_TOKENS。新增模型时在此登记以便「添加模型」自动带出。
 *
 * 注意:键顺序即匹配优先级,更具体的模型名放在前面。
 */
export const MODEL_CONTEXT_TABLE: Record<string, number> = {
  // DeepSeek V4:1M 上下文
  'deepseek-v4': 1_000_000,
  // DeepSeek V3.2 / R1:128K
  'deepseek-chat': 131_072,
  'deepseek-reasoner': 131_072,
  // OpenAI
  'gpt-5': 400_000,
  'gpt-4o': 128_000,
  'gpt-4': 128_000,
  'o1': 200_000,
  'o3': 200_000,
  // Anthropic Claude 3.5/4:200K
  'claude': 200_000,
  // Google Gemini 2.5:1M
  'gemini': 1_000_000,
  // 国产开源/商用
  'qwen': 131_072,
  'glm': 131_072,
  'kimi': 131_072,
  'moonshot': 131_072,
  'llama': 131_072,
};

/** 单模型的上下文配置(与 Go 端 settings.ModelContext 对应,0 = 未设置) */
export interface ModelContext {
  input: number;
  output: number;
}

/** 按模型上下文配置表(模型名 → 上限),来自设置 */
export type ModelContexts = Record<string, ModelContext>;

/** 内置表匹配:未收录返回 null(不区分用户设置) */
export function builtinContextLimit(model: string): number | null {
  const m = (model || '').toLowerCase();
  for (const [key, limit] of Object.entries(MODEL_CONTEXT_TABLE)) {
    if (m.includes(key)) return limit;
  }
  return null;
}

/** 用户在某模型上设置的输入上限(未设置返回 0) */
export function configuredContextLimit(model: string, contexts?: ModelContexts): number {
  const mc = contexts?.[model];
  return mc && typeof mc.input === 'number' && mc.input >= 1024 ? mc.input : 0;
}

/**
 * 计算某模型的输入上下文 token 上限(不兜底):
 * 用户按模型设置 → 内置表 → null(调用方据此判断「该值为估算」)。
 */
export function contextLimitFor(model: string, contexts?: ModelContexts): number | null {
  const own = configuredContextLimit(model, contexts);
  if (own > 0) return own;
  return builtinContextLimit(model);
}

/** auto 模式表内未收录时的兜底上限:与 Go 端 agent.DefaultContextTokens 一致,
 * 保证「Go 按 128K 做压缩判定」与「前端显示的进度条」口径统一。 */
export const DEFAULT_CONTEXT_TOKENS = 131_072;

/**
 * 带兜底的输入上下文上限:状态栏进度条 / StartStream 请求参数统一用它。
 * 模型未设置且表内未收录(或模型名为空)时返回 DEFAULT_CONTEXT_TOKENS——
 * 进度条与统计永不消失,调用方可用 contextLimitFor 是否为 null 判断「该值为估算」。
 */
export function resolveContextLimit(model: string, contexts?: ModelContexts): number {
  return contextLimitFor(model, contexts) ?? DEFAULT_CONTEXT_TOKENS;
}

/** 某模型的输出上限(未设置返回 null = 请求不注入 max_tokens) */
export function outputLimitFor(model: string, contexts?: ModelContexts): number | null {
  const mc = contexts?.[model];
  return mc && typeof mc.output === 'number' && mc.output > 0 ? mc.output : null;
}

/**
 * 解析上下文/输出上限输入:支持 128k / 1m 简写与纯数字(可带千分位、空格)。
 * 空串或无法识别返回 0(0 = 未设置 / 自动)。
 */
export function parseTokenCount(text: string): number {
  const t = (text || '').trim().toLowerCase().replace(/[_,\s]/g, '');
  if (!t) return 0;
  const m = /^(\d+(?:\.\d+)?)([km])?$/.exec(t);
  if (!m) return 0;
  const n = Number(m[1]) * (m[2] === 'm' ? 1048576 : m[2] === 'k' ? 1024 : 1);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.round(n);
}

/** token 数格式化:≥1M 显示 M,≥10000 显示 K,其余完整数字 */
export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${+(n / 1000).toFixed(1)}K`;
  return `${n}`;
}
