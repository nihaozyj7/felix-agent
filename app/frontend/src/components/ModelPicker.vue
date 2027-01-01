<script setup lang="ts">
/**
 * 模型 + 思考程度级联选择器(输入区右下角)。
 *
 * 为什么合成一个控件:模型与思考档位本来就是一次决策的两个维度(选哪个模型、它思考多用力),
 * 拆成两个并排下拉时右排按钮拥挤,且「思考档位随模型能力变化」这层从属关系在外观上看不出来。
 * 交互:点按钮 → 面板上方弹出模型列表;鼠标划过某个模型时,在其外侧显示该模型的思考档位。
 *   - 直接点左列的模型 = 切到该模型并取其第二档思考程度(需求约定的默认行为:
 *     通用档位里默认取第二档(通常是低强度),而不是关闭);
 *   - 在档位浮层里点选 = 先切模型(若不同)再应用该档位。
 * 非当前模型的档位由父组件按模型向后端取(与当前模型的 ThinkingCaps 同源同缓存),
 * 取不到时回退通用档位(THINKING_LEVELS)。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { THINKING_LEVELS, type ThinkingCaps, type ThinkingLevel, type ThinkingOption } from '../types';
import { CheckIcon, ChevronDownIcon } from './icons';

const props = defineProps<{
  model: string;
  modelOptions: string[];
  thinking: ThinkingLevel;
  /** 当前模型的思考能力(后端按模型给出;null = 尚未取到,回退通用档位) */
  thinkingCaps?: ThinkingCaps | null;
  settingLabel?: string;
  inheritedThinking?: string;
  emptyLabel?: string;
  onSelect?: (model: string, level: ThinkingLevel) => void;
  onModelChange?: (name: string) => void;
  onThinkingChange?: (level: ThinkingLevel) => void;
  /** 取某个模型的思考能力(与当前模型同源缓存;浏览器预览模式下没有,回退通用档位) */
  onLoadCaps?: (name: string) => Promise<ThinkingCaps | null>;
}>();

const open = ref(false);
/** 右列正在展示档位的模型(级联的当前分支);默认跟随已选模型 */
const branch = ref('');
const wrapRef = ref<HTMLSpanElement | null>(null);
/** 模型面板根元素(浮层定位要避开它,不能盖住) */
const panelRef = ref<HTMLDivElement | null>(null);

/* ---- 思考档位浮层:独立 fixed 层,贴模型面板外侧跟随 ---- */
/**
 * 为什么做成跟随光标的浮层而不留在面板里:右列档位数随模型变化(小米 2 档、DeepSeek 4 档),
 * 若右列与左列同处一个容器,容器高度会被较高的一列撑开,鼠标划过左列不同模型时面板高度
 * 反复跳动,鼠标下方的命中区跟着挪,导致点不中。独立成 fixed 浮层后它不参与左列布局,
 * 左列高度只由模型数量决定,鼠标移动不再引起任何尺寸重排。
 */
const hoverState = reactive({ show: false, x: 0, y: 0, rowTop: 0, rowH: 0, rowMid: 0 });
/** 浮层自身尺寸(定位时需要,避免超出视口) */
const flyoutRef = ref<HTMLDivElement | null>(null);
/** 浮层实测高度:首次渲染时 offsetHeight 还取不到,先按 0 处理,挂载后再测一次重算位置 */
const flyoutH = ref(0);
/** 浮层**实测**宽度:宽度由内容自适应(不同档位文案长短不同),定位时不能写死,
 *  否则会按估算值算左边界,窗口窄时可能算出越界或贴不到面板。 */
const flyoutW = ref(0);
/**
 * 浮层宽度兜底值:首帧 offsetWidth 还取不到(width 由内容决定,要先渲染才测得到),
 * 先用它估位置,测到后 flyoutStyle 自重算。
 */
const FLYOUT_W_FALLBACK = 112;
/** 浮层与模型面板之间至少留出的空隙(横向距离小一点,两块看着是一套) */
const FLYOUT_GAP = 4;
/** 浮层与视口边缘的留白 */
const VIEWPORT_PAD = 8;
/** 兜底宽度:面板宽度(定位时若拿不到实测矩形,用它估算面板占位) */
const PANEL_FALLBACK_W = 196;
/**
 * 浮层内「第一个档位按钮中心」相对浮层顶部的偏移。
 * 用它反推 top,使第一档与鼠标所在模型名处在同一条水平线上(方便直接点)。
 * 未测量到时按标题高 + 半行高估算。
 */
const firstLevelRef = ref<HTMLButtonElement | null>(null);
const firstLevelOffset = ref(0);

/**
 * 档位浮层位置。
 *
 * 面板贴右展开(right-0),所以面板「右侧」往往就是视口右边缘,原先「优先右侧、放不下就右对齐视口」
 * 会把浮层平移到面板正上方,两层面板叠在一起。现在改为:
 *   1. 横向优先放面板「左侧」(面板左边缘再往左 FLYOUT_GAP);左侧放不下才翻到右侧;
 *      两侧都放不下(窗口极窄)时退化为整体夹在视口内,并靠垂直偏移避开面板。
 *   2. 纵向对齐到光标所在那一行(用行的矩形而不是裸 clientY,行高变化不会让浮层跳)。
 *   3. 最后做一次「与面板矩形重叠」的修正:横向跃迁到不重叠的一侧,实在不行纵向挪到面板上方。
 */
const flyoutStyle = computed(() => {
  const win = typeof window !== 'undefined' ? window : null;
  const w = win ? win.innerWidth : 1920;
  const h = win ? win.innerHeight : 1080;
  const fh = flyoutH.value || 150;
  const fw = flyoutW.value || FLYOUT_W_FALLBACK;
  // 面板矩形:拿不到实测时按「贴右、宽 PANEL_FALLBACK_W」估算
  const pr = panelRef.value?.getBoundingClientRect();
  const panelLeft = pr ? pr.left : w - VIEWPORT_PAD - PANEL_FALLBACK_W;
  const panelRight = pr ? pr.right : w - VIEWPORT_PAD;
  const panelTop = pr ? pr.top : Math.max(VIEWPORT_PAD, h - 320);
  const panelBottom = pr ? pr.bottom : h - VIEWPORT_PAD;

  /* --- 横向:左优先,其次右,都不行就夹进视口 --- */
  const leftOfPanel = panelLeft - FLYOUT_GAP - fw;
  const rightOfPanel = panelRight + FLYOUT_GAP;
  let left: number;
  if (leftOfPanel >= VIEWPORT_PAD) left = leftOfPanel;
  else if (rightOfPanel + fw <= w - VIEWPORT_PAD) left = rightOfPanel;
  else left = Math.min(Math.max(VIEWPORT_PAD, leftOfPanel), w - VIEWPORT_PAD - fw);

  /* --- 纵向:让「第一档」与光标所在模型名对齐,再夹进视口 --- */
  // 光标行的垂直中心
  const rowMid = hoverState.rowMid || (hoverState.rowTop + hoverState.rowH / 2) || hoverState.y;
  // 第一档按钮中心相对浮层顶部的偏移:实测优先,未测到时按「小标题高 + 半行高」估算
  const offset = firstLevelOffset.value || 27;
  let top = rowMid - offset;
  top = Math.min(top, h - VIEWPORT_PAD - fh);
  top = Math.max(VIEWPORT_PAD, top);

  /* --- 重叠修正:万一横向仍与面板相交,纵向挪到面板上方 --- */
  const overlapX = left < panelRight && left + fw > panelLeft;
  const overlapY = top < panelBottom && top + fh > panelTop;
  if (overlapX && overlapY) {
    const above = panelTop - FLYOUT_GAP - fh;
    if (above >= VIEWPORT_PAD) top = above;
    else {
      const below = panelBottom + FLYOUT_GAP;
      if (below + fh <= h - VIEWPORT_PAD) top = below;
    }
  }
  return { left: `${Math.round(left)}px`, top: `${Math.round(top)}px` };
});

/** 鼠标进入某模型行:切分支 + 定位浮层并展示 */
const hoverModel = (name: string, e: MouseEvent): void => {
  branch.value = name;
  hoverState.x = e.clientX;
  hoverState.y = e.clientY;
  // 用行元素矩形而不是裸 clientY 定位,行高变化时浮层跟着行走、不会停在旧坐标
  const row = e.currentTarget instanceof HTMLElement ? e.currentTarget.getBoundingClientRect() : null;
  hoverState.rowTop = row ? row.top : e.clientY;
  hoverState.rowH = row ? row.height : 0;
  hoverState.rowMid = row ? row.top + row.height / 2 : e.clientY;
  hoverState.show = true;
};

/** 键盘聚焦某模型行:与 hoverModel 一样切换分支并展开档位浮层。
 *  定位取行元素矩形(KeyboardEvent 没有坐标)——否则键盘用户永远到不了「具体档位」这一层
 *  (只切高亮、浮层不出现,就没有可聚焦的 menuitemradio)。 */
const focusModel = (name: string, e: FocusEvent): void => {
  branch.value = name;
  const row = e.currentTarget instanceof HTMLElement ? e.currentTarget.getBoundingClientRect() : null;
  hoverState.x = row ? row.left : hoverState.x;
  hoverState.y = row ? row.top + row.height / 2 : hoverState.y;
  hoverState.rowTop = row ? row.top : 0;
  hoverState.rowH = row ? row.height : 0;
  hoverState.rowMid = row ? row.top + row.height / 2 : 0;
  hoverState.show = true;
};

/** 已取到的各模型能力(模型名 → caps) */
const capsMap = reactive(new Map<string, ThinkingCaps>());

/** 浮层尺寸跟随:用 ResizeObserver 而不是 watch(el) ——
 *  切换模型会换掉档位条目而元素本身复用,单纯 watch 元素引用测不到高度变化,
 *  会拿旧高度算位置导致越界。 */
let flyoutRO: ResizeObserver | null = null;
const observeFlyout = (el: HTMLElement | null): void => {
  flyoutRO?.disconnect();
  flyoutRO = null;
  if (!el || typeof ResizeObserver === 'undefined') {
    flyoutH.value = el?.offsetHeight || 0;
    flyoutW.value = el?.offsetWidth || 0;
    return;
  }
  flyoutH.value = el.offsetHeight;
  flyoutW.value = el.offsetWidth;
  flyoutRO = new ResizeObserver(() => {
    flyoutH.value = el.offsetHeight;
    flyoutW.value = el.offsetWidth;
  });
  flyoutRO.observe(el);
};
watch(flyoutRef, (el) => observeFlyout(el), { flush: 'post' });

/**
 * 测量「第一个档位按钮中心」相对浮层顶部的偏移,用于把第一档对齐到光标所在模型名。
 * 测到后写进 firstLevelOffset,flyoutStyle 会跟着重算。
 */
const measureFirstLevel = (): void => {
  const fly = flyoutRef.value;
  const btn = firstLevelRef.value;
  if (!fly || !btn) return;
  const fr = fly.getBoundingClientRect();
  const br = btn.getBoundingClientRect();
  if (fr.height <= 0 || br.height <= 0) return;
  firstLevelOffset.value = br.top + br.height / 2 - fr.top;
};
// 浮层出现 / 切换模型导致档位条目变化后都要重测(元素复用,watch 引用测不到);branchLevels 的 watch 在其定义后注册
watch(flyoutH, () => measureFirstLevel());
watch(flyoutW, () => measureFirstLevel());
onBeforeUnmount(() => {
  flyoutRO?.disconnect();
  flyoutRO = null;
});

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

const panelStyle = ref<Record<string, string>>({});
watch(() => props.model, async name => {
  if (!props.settingLabel || !name || !props.onLoadCaps) return;
  const caps = await props.onLoadCaps(name).catch(() => null);
  if (caps) capsMap.set(name, caps);
}, { immediate: true });
const closeOnScroll = (event: Event) => {
  if (!open.value || !props.settingLabel) return;
  if (event.target instanceof Node && (panelRef.value?.contains(event.target) || flyoutRef.value?.contains(event.target))) return;
  open.value = false;
};
watch(open, value => {
  if (!props.settingLabel) return;
  if (value) window.addEventListener('scroll', closeOnScroll, true);
  else window.removeEventListener('scroll', closeOnScroll, true);
});
onBeforeUnmount(() => window.removeEventListener('scroll', closeOnScroll, true));
const toggle = (): void => {
  open.value = !open.value;
  if (open.value) {
    if (props.settingLabel && wrapRef.value) {
      const r = wrapRef.value.getBoundingClientRect();
      const below = window.innerHeight - r.bottom;
      const down = below >= 280 || below >= r.top;
      panelStyle.value = {
        position: 'fixed', zIndex: '110', margin: '0', right: `${Math.max(8, window.innerWidth - r.right)}px`,
        top: down ? `${r.bottom + 4}px` : 'auto', bottom: down ? 'auto' : `${window.innerHeight - r.top + 4}px`,
        maxHeight: `${Math.min(268, (down ? below : r.top) - 12)}px`,
      };
    }
    branch.value = props.model || props.modelOptions[0] || '';
    void prefetchCaps();
  } else {
    hoverState.show = false;
  }
};

/** 鼠标离开列表区:若没有移进浮层则收起(移进浮层由浮层自己的 mouseenter 取消) */
let hideTimer = 0;
const scheduleHideFlyout = (): void => {
  window.clearTimeout(hideTimer);
  hideTimer = window.setTimeout(() => {
    hoverState.show = false;
  }, 60);
};
const cancelHideFlyout = (): void => {
  window.clearTimeout(hideTimer);
};

/** 某个模型可选的思考档位:有 caps 用 caps,否则回退通用档位。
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
// 切换模型会换掉档位条目(元素复用),这里重测第一档偏移,保证与新档位高度同步
watch(branchLevels, () => nextTick(measureFirstLevel), { flush: 'post' });

/**
 * 直接点模型时用的默认档位 = 该模型的**第二档**(索引 1)。
 * 为什么不是第一档:第一档在多数模型上是「关闭思考」,切模型顺手就把思考关掉并不符合预期;
 * 第二档才是「轻度思考」这类常理默认(四档模型 → 低强度,开/关两档模型 → 开启思考)。
 * 只有一档的模型(纯推理模型、无档位)才回退到第一档。
 */
const defaultLevel = (name: string): ThinkingLevel => {
  const opts = levelsFor(name);
  return opts[1]?.value ?? opts[0]?.value ?? 'off';
};

/** 点击左列模型:切模型 + 取其默认(第二档)思考程度。
 *  先确保该模型的档位已取到再决定默认值:只按通用档位算会在「只有开/关两档」的模型
 *  (小米、豆包等)上得到 low,下发等价于开启、但按钮上会显示「默认」而不是「开」。
 *  本地 RPC 很快,且展开面板时已预取,通常无需等待。 */
const pickModel = async (name: string): Promise<void> => {
  open.value = false;
  if (!capsMap.has(name) && props.onLoadCaps) {
    const caps = await props.onLoadCaps(name).catch(() => null);
    if (caps) capsMap.set(name, caps);
  }
  if (props.onSelect) return props.onSelect(name, defaultLevel(name));
  if (name !== props.model) props.onModelChange?.(name);
  props.onThinkingChange?.(defaultLevel(name));
};

/** 点击右列档位:先切模型(若不同)再应用档位 */
const pickLevel = (level: ThinkingLevel): void => {
  open.value = false;
  if (props.onSelect) return props.onSelect(branch.value || props.model, level);
  if (branch.value && branch.value !== props.model) props.onModelChange?.(branch.value);
  props.onThinkingChange?.(level);
};

/** 当前档位:左列高亮的模型才把档位算作已选 */
const levelActive = (level: ThinkingLevel): boolean =>
  !props.inheritedThinking && (branch.value || props.model) === props.model && level === props.thinking;

/** 按钮上的思考档位短名(「未配置模型」时不显示) */
const currentShort = computed(() => {
  if (props.inheritedThinking) return props.inheritedThinking;
  const opts = levelsFor(props.model);
  const hit = opts.find((o) => o.value === props.thinking);
  return hit ? hit.short || hit.label : '';
});

const buttonTitle = computed(() => {
  if (props.settingLabel) return `${props.settingLabel}：${props.model || props.emptyLabel || '未配置模型'}，点击选择模型和思考程度`;
  const note = props.thinkingCaps?.note;
  const head = `模型与思考程度(当前:${props.model || '未配置'} / ${currentShort.value || '默认'})`;
  const tail = '点模型可直接切换,默认取该模型第二档思考程度(通常为轻度);展开右列可选具体档位。只对当前对话生效';
  return note ? `${head}\n思考能力:${note}\n${tail}` : `${head}\n${tail}`;
});

/* 点击面板外 / Esc 收起(浮层也算面板的一部分,点它不应收起) */
const onDocPointerDown = (e: MouseEvent): void => {
  if (!open.value) return;
  const wrap = wrapRef.value;
  const flyout = flyoutRef.value;
  if (e.target instanceof Node) {
    if (panelRef.value?.contains(e.target)) return;
    if (wrap && wrap.contains(e.target)) return;
    if (flyout && flyout.contains(e.target)) return;
  }
  open.value = false;
  hoverState.show = false;
};
const onDocKeyDown = (e: KeyboardEvent): void => {
  if (e.key === 'Escape' && open.value) {
    open.value = false;
    hoverState.show = false;
  }
};
onMounted(() => {
  document.addEventListener('mousedown', onDocPointerDown);
  document.addEventListener('keydown', onDocKeyDown);
});
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocPointerDown);
  document.removeEventListener('keydown', onDocKeyDown);
  window.clearTimeout(hideTimer);
});

/* 面板收起时同步隐藏浮层 */
watch(open, (v) => {
  if (!v) hoverState.show = false;
});
</script>

<template>
  <span ref="wrapRef" class="relative inline-flex flex-none items-center">
    <button
      class="inline-flex flex-none items-center gap-1 h-6 max-w-[210px] pl-2 pr-5.5 rounded border text-[11px] tracking-[0.02em] transition-colors text-text bg-default border-border hover:border-text-secondary"
      :class="open ? 'border-text-secondary' : ''"
      :title="buttonTitle"
      :aria-label="settingLabel || '模型与思考程度'"
      aria-haspopup="menu"
      :aria-expanded="open"
      @click="toggle"
    >
      <span class="truncate max-w-[124px]">{{ model || emptyLabel || '未配置模型' }}</span>
      <span v-if="model && currentShort" class="flex-none text-text-secondary">· {{ currentShort }}</span>
      <ChevronDownIcon class="absolute right-1.75 top-1/2 -translate-y-1/2 pointer-events-none text-text-secondary" />
    </button>
    <Teleport to="body" :disabled="!settingLabel">
    <!-- 模型面板:只有左列。思考档位不在这个容器里(见下方浮层),这样左列高度只由模型
         数量决定,不会因右列档位数多少而撑高/塌陷。 -->
    <div
      v-if="open"
      ref="panelRef"
      :style="panelStyle"
      class="absolute right-0 bottom-full mb-1 z-40 w-[196px] max-h-[268px] flex flex-col bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
      role="menu"
      :aria-label="settingLabel || '模型与思考程度'"
      @mouseleave="scheduleHideFlyout"
    >
      <div class="flex-none px-3 pt-2 pb-1.5 text-[10px] tracking-[0.04em] text-text-secondary">模型</div>
      <div class="flex-1 min-h-0 overflow-y-auto scroll px-1 pb-1">
        <button v-if="emptyLabel" class="w-full text-left px-2 py-1.5 rounded text-[11px] text-text hover:bg-hover-overlay"
          role="menuitem" @mouseenter="hoverState.show = false" @click="open = false; onSelect?.('', thinking)">
          {{ emptyLabel }} <CheckIcon v-if="!model" class="inline text-status" />
        </button>
        <button
          v-for="m in modelOptions"
          :key="m"
          class="flex items-center gap-1 w-full text-left px-2 py-1.5 rounded text-[11px] tracking-[0.02em] text-text hover:bg-hover-overlay"
          :class="(branch || model) === m ? 'bg-hover-overlay' : ''"
          role="menuitem"
          :title="`切换到 ${m}(思考程度取默认档:第二档)`"
          @mouseenter="hoverModel(m, $event)"
          @focus="focusModel(m, $event)"
          @click="pickModel(m)"
        >
          <span class="flex-1 min-w-0 truncate">{{ m }}</span>
          <CheckIcon v-if="m === model" class="flex-none text-status" />
          <ChevronDownIcon v-else class="flex-none -rotate-90 text-text-secondary opacity-55" />
        </button>
        <div v-if="modelOptions.length === 0" class="px-2 py-2 text-[11px] text-text-secondary">未配置模型,请到设置添加</div>
      </div>
    </div>
    <!-- 思考档位浮层:独立于模型面板的 fixed 层,贴在面板外侧(左优先),不参与左列布局。
         max-h 由视口决定:档位多 + 窗口矮时内部滚动,不会顶出屏幕。
         mouseenter 取消收起计时,保证鼠标能从模型行平滑移进浮层点档位。 -->
    <div
      v-if="open && hoverState.show"
      ref="flyoutRef"
      class="fixed z-50 flex flex-col bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden max-h-[calc(100vh-16px)] w-max min-w-[104px] max-w-[208px]"
      :style="[flyoutStyle, settingLabel ? { zIndex: 111 } : {}]"
      role="menu"
      aria-label="思考程度"
      @mouseenter="cancelHideFlyout"
      @mouseleave="scheduleHideFlyout"
    >
      <div class="flex-none px-3 pt-2 pb-1 text-[10px] tracking-[0.04em] text-text-secondary">思考程度</div>
      <div class="min-h-0 overflow-y-auto scroll px-1.5 pb-1.5">
        <button
          v-for="(o, i) in branchLevels"
          :key="o.value"
          :ref="i === 0 ? (el) => (firstLevelRef = el as HTMLButtonElement | null) : undefined"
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
    </Teleport>
  </span>
</template>
