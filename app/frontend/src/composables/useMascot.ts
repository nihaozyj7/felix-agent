import { computed, inject, ref, type ComputedRef, type InjectionKey } from 'vue';
import type { Settings } from '../types';

export const mascotModeKey: InjectionKey<ComputedRef<Settings['mascotMode']>> = Symbol('mascotMode');
export const mascotWaitingKey: InjectionKey<ComputedRef<'approval' | 'form' | null>> = Symbol('mascotWaiting');

// 整个应用只有一份系统偏好监听，虚拟列表挂载消息时不重复订阅。
const motion = typeof window !== 'undefined' ? window.matchMedia?.('(prefers-reduced-motion: reduce)') : null;
const reduced = ref(!!motion?.matches);
const syncMotion = () => { reduced.value = !!motion?.matches; };
motion?.addEventListener('change', syncMotion);
if (import.meta.hot) import.meta.hot.dispose(() => motion?.removeEventListener('change', syncMotion));

export function useMascot() {
  const mode = inject(mascotModeKey, null);
  return {
    visible: computed(() => mode?.value !== 'off'),
    animated: computed(() => !reduced.value && (mode?.value ?? 'dynamic') === 'dynamic'),
  };
}
