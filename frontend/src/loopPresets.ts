import type { ComputedRef, InjectionKey } from 'vue';

export const loopPresets = [
  { name: '快速', loopRounds: 5, loopStall: 2, loopBudget: 30000 },
  { name: '标准', loopRounds: 12, loopStall: 3, loopBudget: 100000 },
  { name: '严格', loopRounds: 30, loopStall: 5, loopBudget: 300000 },
];

export type LoopLimits = Omit<typeof loopPresets[number], 'name'>;
export const loopPresetKey: InjectionKey<{
  current: ComputedRef<string>;
  apply: (limits: LoopLimits) => void;
}> = Symbol('loopPreset');
