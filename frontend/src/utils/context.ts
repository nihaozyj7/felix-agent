/**
 * 模型上下文窗口支持表(内部维护,数据来自 2026-10 各厂商官方文档)。
 * 键为模型名关键词(小写匹配,模型名包含即命中),值为 token 上限。
 *
 * 用户的权威来源是设置里「模型列表」表格中的「输入上下文」(按模型设置);
 * 本表只在该模型未单独设置时作为自动匹配的兜底,最后再兜到
 * DEFAULT_CONTEXT_TOKENS。新增模型时在此登记以便「添加模型」自动带出。
 *
 * 只登记当前在售的主流模型:已下线/非主流的旧模型(deepseek-chat、
 * deepseek-reasoner、gpt-4/4o、o1、claude 3.x、gemini 2.x 等)不再收录,
 * 由用户在该模型行自行填写输入上下文。
 *
 * 注意:关键词写到「版本级」(如 gemini-4、qwen3.8),不要写成厂商通配
 * (`gemini`/`qwen`/`glm`),否则同厂商的低配旧模型会被误判成大窗口。
 * 键顺序即匹配优先级,更具体的模型名放在前面。
 */
export const MODEL_CONTEXT_TABLE: Record<string, number> = {
  // DeepSeek V4.1-Flash / V4-Pro:1M 上下文(输出上限 384K)
  'deepseek-flash': 1_048_576,
  'deepseek-v4': 1_048_576,
  // OpenAI GPT-6 家族:1.05M 上下文(最大输出 128K)
  'gpt-6': 1_050_000,
  'gpt-5': 400_000,
  // Anthropic Claude 5 代:1M 上下文(最大输出 128K)
  'claude-fable-5': 1_000_000,
  'claude-opus-5': 1_000_000,
  'claude-sonnet-5': 1_000_000,
  'claude-haiku-5': 1_000_000,
  // Google Gemini 4 Argon / Gemini 3.8 Flash:1M
  'gemini-4': 1_048_576,
  'gemini-3.8': 1_048_576,
  // 阿里通义千问 Qwen3.7 / 3.8:1M
  'qwen3.8': 1_048_576,
  'qwen3.7': 1_048_576,
  // 月之暗面 Kimi K3 / K3.1:1M
  'kimi-k3': 1_048_576,
  'moonshot-k3': 1_048_576,
  // 智谱 GLM-5.x:5.3/5.2 为 1M,5.1 及更早为 200K
  'glm-5.3': 1_048_576,
  'glm-5.2': 1_048_576,
  'glm-5.1': 200_000,
  // 字节豆包 Seed 2.x:1024K,turbo 版 256K
  'doubao-seed-2-1-turbo': 262_144,
  'doubao-seed-2-1': 1_048_576,
  'doubao-seed-evolving': 1_048_576,
  // xAI Grok 4.x:500K
  'grok-4': 500_000,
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

/** token 数格式化(全应用唯一口径,状态栏/设置/上下文面板/协同面板共用):
 *  ≥1e9 用 B、≥1M 用 M、≥10000 用 K(字母单位,与各处一致),其余完整数字 */
export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1_000_000_000) return `${+(n / 1_000_000_000).toFixed(1)}B`;
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${+(n / 1000).toFixed(1)}K`;
  return `${n}`;
}
