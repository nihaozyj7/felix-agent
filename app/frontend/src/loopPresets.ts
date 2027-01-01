import type { ComputedRef, InjectionKey } from 'vue';

/** Loop 验收档位。轮次是固定的检测次数，不是 token 预算。 */
export const loopPresets = [
  { name: '快速', level: 'fast', loopRounds: 1 },
  { name: '标准', level: 'standard', loopRounds: 2 },
  { name: '严格', level: 'strict', loopRounds: 5 },
] as const;

export type LoopLimits = Omit<typeof loopPresets[number], 'name'>;
export const loopPresetKey: InjectionKey<{
  current: ComputedRef<string>;
  apply: (limits: LoopLimits) => void;
}> = Symbol('loopPreset');
