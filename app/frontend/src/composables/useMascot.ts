import { computed, inject, type ComputedRef, type InjectionKey } from 'vue';
import type { Settings } from '../types';

export const mascotModeKey: InjectionKey<ComputedRef<Settings['mascotMode']>> = Symbol('mascotMode');
export const mascotWaitingKey: InjectionKey<ComputedRef<'approval' | 'form' | null>> = Symbol('mascotWaiting');

export function useMascot() {
  const mode = inject(mascotModeKey, null);
  return {
    visible: computed(() => mode?.value !== 'off'),
    animated: computed(() => (mode?.value ?? 'dynamic') === 'dynamic'),
  };
}
