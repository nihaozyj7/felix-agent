import type { ComputedRef, InjectionKey } from 'vue';

/** 验收等级预设:第一项「快速」是默认档。调节入口只在输入框工具栏的下拉框。 */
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
