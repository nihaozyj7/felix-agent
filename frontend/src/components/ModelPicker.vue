<script setup lang="ts">
/**
 * 模型 + 思考程度级联选择器(输入区右下角)。
 *
 * 为什么合成一个控件:模型与思考档位本来就是一次决策的两个维度(选哪个模型、它思考多用力),
 * 拆成两个并排下拉时右排按钮拥挤,且「思考档位随模型能力变化」这层从属关系在外观上看不出来。
 * 交互:点按钮 → 面板上方弹出两列(左列模型 / 右列该模型的思考档位)。
 *   - 直接点左列的模型 = 切到该模型并取其第一档思考程度(需求约定的默认行为);
 *   - 左右列任意点选 = 先切模型(若不同)再应用该档位。
 * 非当前模型的档位由父组件按模型向后端取(与当前模型的 ThinkingCaps 同源同缓存),
 * 取不到时回退通用四档(THINKING_LEVELS)。
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { THINKING_LEVELS, type ThinkingCaps, type ThinkingLevel, type ThinkingOption } from '../types';
import { CheckIcon, ChevronDownIcon } from './icons';

const props = defineProps<{
  model: string;
  modelOptions: string[];
  thinking: ThinkingLevel;
  /** 当前模型的思考能力(后端按模型给出;null = 尚未取到,回退通用四档) */
  thinkingCaps?: ThinkingCaps | null;
  onModelChange: (name: string) => void;
  onThinkingChange: (level: ThinkingLevel) => void;
  /** 取某个模型的思考能力(与当前模型同源缓存;浏览器预览模式下没有,回退通用四档) */
  onLoadCaps?: (name: string) => Promise<ThinkingCaps | null>;
}>();

const open = ref(false);
/** 右列正在展示档位的模型(级联的当前分支);默认跟随已选模型 */
const branch = ref('');
const wrapRef = ref<HTMLSpanElement | null>(null);

/** 已取到的各模型能力(模型名 → caps) */
const capsMap = reactive(new Map<string, ThinkingCaps>());

/** 当前模型的 caps 一到就记进缓存(父组件异步取回,右列随即可用) */
watch(
  () => props.thinkingCaps,
  (caps) => {
    if (caps && props.model) capsMap.set(props.model, caps);
  },
  { immediate: true },
);

/** 展开时把各模型的档位一次性取全(数量等于设置里的模型列表,单次开销可忽略) */
const prefetchCaps = async (): Promise<void> => {
  const fn = props.onLoadCaps;
  if (!fn) return;
  const missing = props.modelOptions.filter((m) => m && !capsMap.has(m));
  await Promise.all(
    missing.map(async (m) => {
      const caps = await fn(m).catch(() => null);
      if (caps) capsMap.set(m, caps);
    }),
  );
};

const toggle = (): void => {
  open.value = !open.value;
  if (open.value) {
    branch.value = props.model || props.modelOptions[0] || '';
    void prefetchCaps();
  }
};

/** 某个模型可选的思考档位:有 caps 用 caps,否则回退通用四档。
 *  当前模型的当前档位不在可选项里时(从能关思考的模型切到关不掉的模型)追加一项
 *  「默认」只用于显示,避免右列没有任何选中项;请求仍按原档位下发,后端会降级处理。 */
const levelsFor = (name: string): ThinkingOption[] => {
  const caps = capsMap.get(name);
  const base: ThinkingOption[] = caps && caps.options.length ? caps.options : THINKING_LEVELS.map((o) => ({ ...o }));
  if (name !== props.model || base.some((o) => o.value === props.thinking)) return base;
  const level = THINKING_LEVELS.find((o) => o.value === props.thinking);
  return [
    ...base,
    {
      value: props.thinking,
      label: level?.label || props.thinking,
      short: '默认',
      desc: '该模型不支持此档位,按服务端默认处理',
    },
  ];
};

const branchLevels = computed<ThinkingOption[]>(() => levelsFor(branch.value || props.model));

/** 该模型的第一档(直接点模型时用) */
const firstLevel = (name: string): ThinkingLevel => levelsFor(name)[0]?.value ?? 'off';

/** 点击左列模型:切模型 + 取其第一档思考程度 */
const pickModel = (name: string): void => {
  open.value = false;
  if (name !== props.model) props.onModelChange(name);
  props.onThinkingChange(firstLevel(name));
};

/** 点击右列档位:先切模型(若不同)再应用档位 */
const pickLevel = (level: ThinkingLevel): void => {
  open.value = false;
  if (branch.value && branch.value !== props.model) props.onModelChange(branch.value);
  props.onThinkingChange(level);
};

/** 当前档位:左列高亮的模型才把档位算作已选 */
const levelActive = (level: ThinkingLevel): boolean =>
  (branch.value || props.model) === props.model && level === props.thinking;

/** 按钮上的思考档位短名(「未配置模型」时不显示) */
const currentShort = computed(() => {
  const opts = levelsFor(props.model);
  const hit = opts.find((o) => o.value === props.thinking);
  return hit ? hit.short || hit.label : '';
});

const buttonTitle = computed(() => {
  const note = props.thinkingCaps?.note;
  const head = `模型与思考程度(当前:${props.model || '未配置'} / ${currentShort.value || '默认'})`;
  const tail = '点模型可直接切换,默认取该模型第一档思考程度;展开右列可选具体档位。只对当前对话生效';
  return note ? `${head}\n思考能力:${note}\n${tail}` : `${head}\n${tail}`;
});

/* 点击面板外 / Esc 收起 */
const onDocPointerDown = (e: MouseEvent): void => {
  if (!open.value) return;
  const wrap = wrapRef.value;
  if (wrap && e.target instanceof Node && !wrap.contains(e.target)) open.value = false;
};
const onDocKeyDown = (e: KeyboardEvent): void => {
  if (e.key === 'Escape' && open.value) open.value = false;
};
onMounted(() => {
  document.addEventListener('mousedown', onDocPointerDown);
  document.addEventListener('keydown', onDocKeyDown);
});
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocPointerDown);
  document.removeEventListener('keydown', onDocKeyDown);
});
</script>

<template>
  <span ref="wrapRef" class="relative inline-flex flex-none items-center">
    <button
      class="inline-flex flex-none items-center gap-1 h-6 max-w-[210px] pl-2 pr-5.5 rounded border text-[11px] tracking-[0.02em] transition-colors text-text bg-default border-border hover:border-text-secondary"
      :class="open ? 'border-text-secondary' : ''"
      :title="buttonTitle"
      aria-label="模型与思考程度"
      aria-haspopup="menu"
      :aria-expanded="open"
      @click="toggle"
    >
      <span class="truncate max-w-[124px]">{{ model || '未配置模型' }}</span>
      <span v-if="currentShort" class="flex-none text-text-secondary">· {{ currentShort }}</span>
      <ChevronDownIcon class="absolute right-1.75 top-1/2 -translate-y-1/2 pointer-events-none text-text-secondary" />
    </button>
    <!-- 级联面板:左列模型,右列该模型的思考档位(向上弹出,避让输入框) -->
    <div
      v-if="open"
      class="absolute right-0 bottom-full mb-1 z-40 flex bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
      role="menu"
      aria-label="模型与思考程度"
    >
      <div class="w-[184px] max-h-[268px] overflow-y-auto p-1 scroll">
        <div class="px-2 pt-1 pb-1.5 text-[10px] tracking-[0.04em] text-text-secondary">模型</div>
        <button
          v-for="m in modelOptions"
          :key="m"
          class="flex items-center gap-1 w-full text-left px-2 py-1.5 rounded text-[11px] tracking-[0.02em] text-text hover:bg-hover-overlay"
          :class="(branch || model) === m ? 'bg-hover-overlay' : ''"
          role="menuitem"
          :title="`切换到 ${m}(思考程度取第一档)`"
          @mouseenter="branch = m"
          @focus="branch = m"
          @click="pickModel(m)"
        >
          <span class="flex-1 min-w-0 truncate">{{ m }}</span>
          <CheckIcon v-if="m === model" class="flex-none text-status" />
          <ChevronDownIcon v-else class="flex-none -rotate-90 text-text-secondary opacity-55" />
        </button>
        <div v-if="modelOptions.length === 0" class="px-2 py-2 text-[11px] text-text-secondary">未配置模型,请到设置添加</div>
      </div>
      <div class="w-[136px] border-l border-border max-h-[268px] overflow-y-auto p-1 scroll">
        <div class="px-2 pt-1 pb-1.5 text-[10px] tracking-[0.04em] text-text-secondary">思考程度</div>
        <button
          v-for="o in branchLevels"
          :key="o.value"
          class="flex items-center gap-1 w-full text-left px-2 py-1.5 rounded text-[11px] tracking-[0.02em] text-text hover:bg-hover-overlay"
          :class="levelActive(o.value) ? 'text-status' : ''"
          role="menuitemradio"
          :aria-checked="levelActive(o.value)"
          :title="o.desc ? `${o.label}:${o.desc}` : o.label"
          @click="pickLevel(o.value)"
        >
          <span class="flex-1 min-w-0 truncate">{{ o.label }}</span>
          <CheckIcon v-if="levelActive(o.value)" class="flex-none" />
        </button>
      </div>
    </div>
  </span>
</template>
