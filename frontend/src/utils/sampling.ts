/**
 * 模型级采样参数(温度 / top_p)覆盖表。
 *
 * 与 Go 端 `settings.ModelParams` 一一对应:模型名 → { temperature, topP }。
 * 温度 0 与 top_p(0,1] 都是合法取值,所以「未设置」不能用 0 表示,
 * 统一用哨兵 PARAM_INHERIT(-1)= 跟随设置里的全局值。
 */

/** 「跟随全局」哨兵(与 Go 端 ParamInherit 一致) */
export const PARAM_INHERIT = -1;

/** 单模型的采样参数覆盖(-1 = 跟随全局) */
export interface ModelParamOverride {
  temperature: number; // 0~2
  topP: number; // (0,1]
}

/** 按模型的采样参数覆盖表(来自设置) */
export type ModelParams = Record<string, ModelParamOverride>;

/** 读某模型的覆盖值(未设置的两项都是 PARAM_INHERIT) */
export function paramOf(model: string, params?: ModelParams): ModelParamOverride {
  const p = params?.[model];
  return {
    temperature: typeof p?.temperature === 'number' ? p.temperature : PARAM_INHERIT,
    topP: typeof p?.topP === 'number' ? p.topP : PARAM_INHERIT,
  };
}
