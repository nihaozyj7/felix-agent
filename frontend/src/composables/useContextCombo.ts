import { computed, ref, watch } from 'vue';

/**
 * 「上下文数量」组合控件(从 SettingsModal.vue 抽出):
 *
 * 既可下拉选预设,也可直接输入(auto / 128k / 1m 简写 / 纯 token 数);
 * 输入能解析就立即生效,失焦时规整为最终值,无法识别则回退当前生效值。
 */

export interface CtxPreset {
  key: string;
  label: string;
  value: number;
}

export interface UseContextComboOptions {
  /** 预设项(与模板下拉共用) */
  presets: readonly CtxPreset[];
  /** 读取当前生效值 */
  get: () => number | 'auto';
  /** 写入新值 */
  set: (v: number | 'auto') => void;
}

/**
 * 解析输入:空=自动;支持 128k / 1m 简写与纯数字;
 * 无法识别返回 null(中间态不提交)
 */
export function parseCtxInput(text: string): number | 'auto' | null {
  const t = text.trim().toLowerCase().replace(/[_,\s]/g, '');
  if (!t) return 'auto';
  const m = /^(\d+(?:\.\d+)?)([km])?$/.exec(t);
  if (!m) return null;
  const n = Number(m[1]) * (m[2] === 'm' ? 1048576 : m[2] === 'k' ? 1024 : 1);
  if (!Number.isFinite(n) || n <= 0) return null;
  return Math.max(1024, Math.round(n));
}

export function useContextCombo(opts: UseContextComboOptions) {
  /** 下拉菜单是否展开 */
  const ctxOpen = ref(false);
  /** 是否正在手动输入(为 true 时不同步外部值,避免刚敲的字符被覆盖) */
  const ctxEditing = ref(false);
  const ctxText = ref(opts.get() === 'auto' ? '' : String(opts.get()));

  watch(
    opts.get,
    (v) => {
      if (ctxEditing.value) return;
      ctxText.value = v === 'auto' ? '' : String(v);
    },
    { immediate: true }
  );

  /** 输入框实时改写:能解析就立刻生效 */
  const onCtxInput = (raw: string) => {
    ctxText.value = raw;
    const v = parseCtxInput(raw);
    if (v === null) return;
    opts.set(v);
  };

  /** 失焦时把输入框规整为最终生效值(如输入 "128k" → 131072) */
  const onCtxBlur = () => {
    ctxEditing.value = false;
    const v = parseCtxInput(ctxText.value);
    if (v === null) {
      /* 无法识别:回退到当前生效值 */
      const cur = opts.get();
      ctxText.value = cur === 'auto' ? '' : String(cur);
      return;
    }
    opts.set(v);
    ctxText.value = v === 'auto' ? '' : String(v);
  };

  /** 选择预设值 */
  const pickCtx = (value: number | 'auto') => {
    opts.set(value);
    ctxText.value = value === 'auto' ? '' : String(value);
    ctxOpen.value = false;
  };

  /** 当前生效值的可读描述(输入框右侧提示) */
  const ctxCurrentLabel = computed(() => {
    const l = opts.get();
    if (l === 'auto') return '自动';
    return opts.presets.find((p) => p.value === l)?.label ?? `${l} tokens`;
  });

  return { ctxOpen, ctxEditing, ctxText, onCtxInput, onCtxBlur, pickCtx, ctxCurrentLabel };
}
