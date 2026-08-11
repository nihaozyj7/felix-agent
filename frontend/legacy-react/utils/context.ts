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
 * 表内未收录返回 null(状态栏不显示占比)。
 */
export function contextLimitFor(model: string, setting: number | 'auto'): number | null {
  if (setting !== 'auto' && typeof setting === 'number' && setting > 0) return setting;
  const m = (model || '').toLowerCase();
  for (const [key, limit] of Object.entries(MODEL_CONTEXT_TABLE)) {
    if (m.includes(key)) return limit;
  }
  return null;
}

/** token 数格式化:≥1M 显示 M,≥10000 显示 K,其余完整数字 */
export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${+(n / 1000).toFixed(1)}K`;
  return `${n}`;
}
