/**
 * 模型上下文窗口支持表(内部维护)。
 * 键为模型名关键词(小写匹配,模型名包含即命中),值为 token 上限。
 * 新增模型时在此登记;设置中的「上下文数量」选 auto 时按此表匹配,
 * 用户也可手动设定具体 token 数覆盖。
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

/**
 * 计算某模型的上下文 token 上限。
 * setting 为数字时直接采用(用户自定义);为 'auto' 时查内置表,
 * 表内未收录返回 null。
 */
export function contextLimitFor(model: string, setting: number | 'auto'): number | null {
  if (setting !== 'auto' && typeof setting === 'number' && setting > 0) return setting;
  const m = (model || '').toLowerCase();
  for (const [key, limit] of Object.entries(MODEL_CONTEXT_TABLE)) {
    if (m.includes(key)) return limit;
  }
  return null;
}

/** auto 模式表内未收录时的兜底上限:与 Go 端 agent.DefaultContextTokens 一致,
 * 保证「Go 按 128K 做压缩判定」与「前端显示的进度条」口径统一。 */
export const DEFAULT_CONTEXT_TOKENS = 131_072;

/**
 * 带兜底的上下文上限解析:状态栏进度条 / 上下文画布 / StartStream 请求参数统一用它。
 * 表内未收录(或模型名为空)时返回 DEFAULT_CONTEXT_TOKENS——进度条与统计永不消失,
 * 调用方可用 contextLimitFor 是否为 null 判断「该值为估算」。
 */
export function resolveContextLimit(model: string, setting: number | 'auto'): number {
  return contextLimitFor(model, setting) ?? DEFAULT_CONTEXT_TOKENS;
}

/** token 数格式化:≥1M 显示 M,≥10000 显示 K,其余完整数字 */
export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${+(n / 1000).toFixed(1)}K`;
  return `${n}`;
}
