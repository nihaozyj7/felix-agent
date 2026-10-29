<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { ProcessState, ProcessStep, Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { StepChevronIcon, ToolIcon } from './icons';
import FinalAnswer from './FinalAnswer.vue';
import ProcessStatus from './ProcessStatus.vue';
import ThinkingStep from './ThinkingStep.vue';
import ToolStep from './ToolStep.vue';
import WaveDots from './WaveDots.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

/**
 * 单轮回复块:一轮 = 「正文(完整 markdown)」+ 一条工具调用概览行。
 *
 * 预期形态(概览行把本块所有工具调用按时间顺序挤在一行,更早的会被挤出左侧):
 *   开始功能 A:打开对话提速。
 *                 读取文件,搜索文本,编辑文件 ⣾    5 个工具调用
 *
 * 本块没有工具调用时,概览行整行都不显示(不显示「N 段思考」之类的占位);正文行与
 * 概览行也都不显示耗时/tok/s——实时总耗时由气泡右下角外侧的统一位置承担。
 *
 * 点击工具调用条所在行 → 在该轮下方内联展开完整过程(思考段 + 工具调用详情)。
 * 展开区用 v-if 挂载、detailSteps 是懒求值的 computed,未展开时不渲染也不构建
 * 任何步骤节点——多轮长对话的气泡渲染压力主要来自这些隐藏步骤。
 */
const props = defineProps<{
  /** 本轮正文段(播放视图:分批播放时文本按播放进度截断) */
  bodySegs: Extract<Seg, { type: 'text' }>[];
  /** 本轮全部段(数据层口径:实时反映工具执行状态,不等播放进度) */
  segs: Seg[];
  /** 本轮仍在进行中(流式) */
  streaming: boolean;
  /** 流式已用时长文本(执行态行用) */
  elapsed?: string;
  /** 实时输出速率(token/秒;0 = 不显示) */
  tokRate: number;
  onOpenPath: (path: string) => void;
}>();

/** 正文段(一轮通常一段;多段时按段序依次渲染) */
const bodySegs = computed(() => props.bodySegs);
/** 思考段 */
const thinkSegs = computed(() => props.segs.filter((s) => s.type === 'think'));
/** 工具段(不含 show_files:展示附件由气泡尾部统一渲染) */
const toolSegs = computed(() =>
  props.segs.filter((s): s is ToolSeg => s.type === 'tool' && s.tool !== 'show_files')
);
/** 是否有可展开的过程内容 */
const hasDetail = computed(() => thinkSegs.value.length > 0 || toolSegs.value.length > 0);

/** 展开状态(默认收起;收起时不渲染步骤树) */
const open = ref(false);
/** 根元素(找外层滚动容器用) */
const rootRef = ref<HTMLElement | null>(null);

/** 最近的可滚动祖先(消息列表的滚动容器) */
function scrollBox(el: HTMLElement | null): HTMLElement | null {
  let n = el?.parentElement ?? null;
  while (n) {
    const oy = getComputedStyle(n).overflowY;
    if (oy === 'auto' || oy === 'scroll') return n;
    n = n.parentElement;
  }
  return null;
}

const toggle = () => {
  if (!hasDetail.value) return;
  /* 切换前先让外层滚动容器锁住当前滚动位置(事件名与 MessageList 约定一致)。
   * 详情一次插入可达上千 px,不锁的话浏览器滚动锚定与列表的「跟随底部 / 高度补测校正」
   * 会把视口挪走——表现为「点开详情后视口跳到中间」,而不是「从工具条下方往下展开」。 */
  scrollBox(rootRef.value)?.dispatchEvent(new CustomEvent('felix-detail-toggle'));
  open.value = !open.value;
};

/** 工具条:按调用先后顺序逐条列出工具名(最早在左、最新在右),运行中的那条带转圈。
 * 一行能放下多少就显示多少,真放不下时更早的才被挤出左侧(点开详情才逐条展开)。 */
const stripItems = computed(() =>
  toolSegs.value.map((s) => ({
    key: s.id,
    name: s.label || toolLabel(s.tool),
    running: s.status === 'running',
  }))
);

/** 概览行只在本块真的有工具调用时出现:没有工具调用就连这一行都不显示 */
const showTools = computed(() => toolSegs.value.length > 0);

/** 失败/被拒绝的工具调用数 */
const failedCount = computed(
  () => toolSegs.value.filter((s) => s.status === 'error' || s.status === 'denied').length
);

/** 概览行右侧 meta(只显示工具调用数与失败数,不显示耗时——
 * 时间信息统一由气泡右下角外侧的 .reply-elapsed 与完成后的 StatsLine 承担) */
const metaText = computed(() => {
  if (toolSegs.value.length === 0) return '';
  const parts = [`${toolSegs.value.length} 个工具调用`];
  if (failedCount.value > 0) parts.push(`${failedCount.value} 个失败`);
  return parts.join(' · ');
});

/* ---------- 本轮进行中的状态行(尚未有正文时显示) ---------- */
/** 本轮最后仍在进行的段 */
const runningSeg = computed<Seg | undefined>(() => {
  const list = props.segs;
  for (let i = list.length - 1; i >= 0; i--) {
    const s = list[i];
    if (s.type === 'tool' ? s.status === 'running' : s.open) return s;
  }
  return undefined;
});

const state = computed<ProcessState>(() => {
  if (props.segs.length === 0) return 'waiting';
  const s = runningSeg.value;
  if (!s) return 'done';
  if (s.type === 'tool') return 'tools';
  if (s.type === 'think') return 'thinking';
  return 'output';
});

/** 工具调用条尾部的实时执行态(流式中才有),让用户知道模型此刻在等什么:
 *  - thinking:最后活动的段是思考段 → 模型正在思考
 *  - waiting :没有任何段在进行(段都闭合、新段还没到) → 正在等待下一次响应
 *  - null    :工具执行中(工具条自身那条带转圈)或正文正在输出(正文有流式光标),都不需要额外提示 */
const liveState = computed<'thinking' | 'waiting' | null>(() => {
  if (!props.streaming) return null;
  if (props.segs.length === 0) return 'waiting';
  const s = runningSeg.value;
  if (!s) return 'waiting';
  if (s.type === 'think') return 'thinking';
  return null;
});

/* ---------- 思考流预览(模型正在思考时在状态行下方内联显示) ---------- */
/** 预览保留的正文上限:超出后从头部丢弃(丢掉的早就滑出可视区,看不出变化) */
const PEEK_KEEP = 1200;

/** 句末标点:一句话真的说完(硬边界)。换行也算一刀——压平前它确实是一行的结束 */
const PEEK_HARD_MARKS = '。！？!?；;…';
/** 次级标点(软边界):只在「还没有任何完整句子、正文却已经很长」时兜底,避免长时间一片空白 */
const PEEK_SOFT_MARKS = '，,、：:';
/** 触发软边界的正文长度阈值:短句仍在生成中就先按兵不动,免得逐字抖动 */
const PEEK_SOFT_MIN = 120;
/** 少于这个字数不显示预览:超短思考(只有半句话)在容器里一闪而过,
 *  反而像界面抖动,不如干脆不显示 */
const PEEK_MIN_CHARS = 10;

/**
 * 收拢思考正文里的空白:行内连续空白压成一个空格,换行保留且只保留一个。
 *
 * 模型的思考正文换行非常多(常见一句一行、段间空行),原样保留会让空行把
 * 有限的预览高度占满;但一句一行直接拼成一整段又太糊——保留一个换行当段落边界,
 * 读起来有自然断句,又不浪费行高。连续空行(段间空行)统一压成一个换行。
 * (完整思考正文的原始排版仍可点开本轮详情查看。)
 */
function flattenPeek(text: string): string {
  return text
    .replace(/[^\S\n]+/g, ' ') // 行内连续空白(空格/制表/全角空格外的空白)压成一个空格
    .replace(/[^\S\n]*\n[^\S\n]*/g, '\n') // 换行两侧的空白清掉,避免行尾空格导致额外折行
    .replace(/\n{2,}/g, '\n') // 连续换行(段间空行)压成一个换行
    .trim();
}

/**
 * 句子级采样(D):只取「已经说完」的部分——截到最后一个句末标点之后。
 *
 * 为什么不用「末尾 N 字」:模型吐字速度是阅读速度的十倍级,末尾窗口每个 chunk 都在变,
 * 内容整块替换、还不时把读者正看的那半句换掉,看上去就是「飞快地闪」。
 * 按句子推进后,一句话生成期间显示内容完全不变(computed 返回同一个字符串,
 * Vue 连 DOM 都不会碰),只在句号落下时前进一截,频率天然降到「几秒一次」,可以读。
 *
 * 还没有任何句末标点时返回空串(宁可先不显示,也不显示正在被切碎的半句);
 * 但正文已经很长仍无硬边界(模型输出整段无标点)时退回软边界,避免长时间空白。
 */
function committedPeek(text: string): string {
  let end = -1;
  for (let i = text.length - 1; i >= 0; i--) {
    if (PEEK_HARD_MARKS.includes(text[i])) {
      end = i + 1;
      break;
    }
  }
  if (end < 0 && text.length >= PEEK_SOFT_MIN) {
    for (let i = text.length - 1; i >= 0; i--) {
      if (PEEK_SOFT_MARKS.includes(text[i])) {
        end = i + 1;
        break;
      }
    }
  }
  return end > 0 ? text.slice(0, end) : '';
}

/**
 * 思考流预览:模型「正在思考」时,把该思考段已说完的正文内联显示在状态行下方,
 * 让人不必点开详情就能看到模型在想什么。
 *
 * 只在「最后活动的段是仍在输出的思考段」时出现:工具执行、正文输出、回复完成后都自动消失
 * (回看全文仍走工具条展开);已经展开详情时不重复显示(展开区里就是完整思考正文)。
 */
const thinkPeek = computed(() => {
  if (!props.streaming || open.value) return '';
  const s = runningSeg.value;
  if (!s || s.type !== 'think' || !s.open || !s.text) return '';
  const t = committedPeek(flattenPeek(s.text));
  /* 内容太短不显示容器:短短半句话既看不清也会让气泡一鼓一瘪 */
  if (t.length < PEEK_MIN_CHARS) return '';
  return t.length > PEEK_KEEP ? t.slice(-PEEK_KEEP) : t;
});

/* ---------- 预览视口:固定 3 行 + rAF 缓动滚动(B) ---------- */
/** 预览视口元素(高度固定 3 行,内容在其中向上流动) */
const peekViewport = ref<HTMLElement | null>(null);
let peekRaf = 0;

/**
 * 把预览视口的 scrollTop 缓动追赶到底部,而不是直接跳到位。
 *
 * 句子级采样让内容一次「长高」一截(可能一两行),若直接滚到底,视觉上仍是一次硬跳;
 * 每帧只走剩余距离的 18%,约 0.2s 走完大半,读起来是文字被缓缓向上推的字幕感,
 * 视线可以跟着同一行往上走,不会丢位置。
 *
 * 内容变短(换了一个思考段、或头部超出上限被丢弃)时直接落位、不做缓动——
 * 否则会看到内容倒着往回滚;被丢弃的部分本来就在可视区上方,看不出跳变。
 */
function settlePeekScroll() {
  const el = peekViewport.value;
  if (!el) return;
  const target = Math.max(0, el.scrollHeight - el.clientHeight);
  if (el.scrollTop > target + 1) {
    el.scrollTop = target;
    return;
  }
  cancelAnimationFrame(peekRaf);
  const step = () => {
    const box = peekViewport.value;
    if (!box) {
      peekRaf = 0;
      return;
    }
    const goal = Math.max(0, box.scrollHeight - box.clientHeight);
    const diff = goal - box.scrollTop;
    if (Math.abs(diff) < 0.5) {
      box.scrollTop = goal;
      peekRaf = 0;
      return;
    }
    box.scrollTop += diff * 0.18;
    peekRaf = requestAnimationFrame(step);
  };
  peekRaf = requestAnimationFrame(step);
}

watch(thinkPeek, (text) => {
  if (!text) {
    /* 预览消失(工具开始 / 正文开始 / 回复结束):停掉未走完的缓动 */
    cancelAnimationFrame(peekRaf);
    peekRaf = 0;
    return;
  }
  nextTick(settlePeekScroll);
});

onBeforeUnmount(() => {
  cancelAnimationFrame(peekRaf);
  peekRaf = 0;
});

/** 执行态行(等待 / 思考中 / 工具执行中 / 输出中)是否显示:
 * 本块已有工具调用时一律由工具调用条自己表达执行态(运行中转圈 + 思考中/等待响应徽标),
 * 不再额外占一行;本块已有正文时正文本身就在流式增长,也不需要;
 * 其余情况(还没有任何内容可看)必须给出一行状态,否则气泡内容区会整片空白。 */
const showStatus = computed(() => {
  if (!props.streaming) return false;
  if (showTools.value) return false;
  if (bodySegs.value.length > 0) return false;
  return true;
});

/** 状态行实际用的状态:流式中但没有任何段在进行(上一段已闭合、下一段还没到)时
 * 按「等待响应」展示——直接给 done 会误报「已回复/已思考」,而此刻回复远未结束。 */
const effState = computed<ProcessState>(() =>
  props.streaming && state.value === 'done' ? 'waiting' : state.value
);

/** 工具名序列(调用顺序)与运行中下标 */
const toolNames = computed(() => toolSegs.value.map((s) => s.label || toolLabel(s.tool)));
const runningIdx = computed(() => {
  const r = runningSeg.value;
  if (!r || r.type !== 'tool') return -1;
  return toolSegs.value.findIndex((s) => s.id === r.id);
});

/* ---------- 展开区:本轮完整过程(懒求值:未展开时不会被访问) ---------- */
const detailSteps = computed<ProcessStep[]>(() => {
  const list = props.segs;
  const out: ProcessStep[] = [];
  for (let i = 0; i < list.length; i++) {
    const s = list[i];
    if (s.type === 'think') {
      out.push({
        key: `think-${s.id}`,
        comp: ThinkingStep,
        props: { text: s.text, streaming: s.open, compact: true },
      });
      continue;
    }
    /* 正文已在卡片正文区渲染;展示附件由气泡尾部渲染 */
    if (s.type === 'text') continue;
    if (s.tool === 'show_files') continue;
    /* 工具逐条展示(与上方工具条一一对应,顺序一致):点开某条看它的参数与结果 */
    out.push({ key: `tool-${s.id}`, comp: ToolStep, props: { seg: s, compact: true } });
  }
  return out;
});

/* ---------- 工具调用条的插入 / 挤出动画 ----------
 * 工具条靠「overflow:hidden + 右对齐」只留最新的几条,但新调用直接插进来时,左侧那条会被
 * 一刀切掉一半(露出半个工具名,很难看)。这里改成:先量出每条的真实宽度、算出哪些放不下,
 * 放不下的打上 stripped 类——宽度平滑收到 0 + 淡出(观感就是「被挤进去」),
 * 新出现的调用则播一次从右滑入的动画。整个工具条仍然「最新的一定完整可见」。 */
const rowRef = ref<HTMLElement | null>(null);
const stripRef = ref<HTMLElement | null>(null);
/** 放不下、正在(或已经)收起的调用 key */
const hiddenKeys = ref<Set<string>>(new Set());
/** 正在播进场动画的 key */
const enteringKeys = ref<Set<string>>(new Set());
/** key → 元素(量宽度用) */
const chipEls = new Map<string, HTMLElement>();
/** 已经出现过的 key:首次挂载就存在的直接视为「已见过」,历史气泡重挂载时不会再抖一遍 */
const seenKeys = new Set<string>();

const setChipEl = (key: string, el: any) => {
  if (el) chipEls.set(key, el as HTMLElement);
  else chipEls.delete(key);
};

/* ---------- 吸顶态 ----------
 * 展开后详情可能很长,工具行会黏在滚动容器顶部(见 tailwind.css 的 .round-tools.open)。
 * 但「刚展开、还紧贴正文」和「已经滚上去固定住了」在视觉上是两件事,后者需要提示,
 * 否则正文从工具行底下穿过时用户会以为工具行还是正文的一部分。
 * 判断方式:工具行顶边是否已经贴到滚动容器的边框内侧(sticky 相对 padding box 定位)。 */
const stuck = ref(false);
let stickRaf = 0;
let stickBox: HTMLElement | null = null;

function updateStuck() {
  stickRaf = 0;
  const row = rowRef.value;
  if (!open.value || !row) {
    if (stuck.value) stuck.value = false;
    return;
  }
  if (!stickBox || !stickBox.isConnected) stickBox = scrollBox(row);
  const box = stickBox;
  if (!box) return;
  const boxTop = box.getBoundingClientRect().top + box.clientTop;
  const next = row.getBoundingClientRect().top <= boxTop + 0.5;
  if (next !== stuck.value) stuck.value = next;
}

function onStickScroll() {
  if (stickRaf) return;
  stickRaf = requestAnimationFrame(updateStuck);
}

/** 解除滚动监听并复位吸顶态 */
function detachStick() {
  stickBox?.removeEventListener('scroll', onStickScroll);
  stickBox = null;
  if (stickRaf) {
    cancelAnimationFrame(stickRaf);
    stickRaf = 0;
  }
  if (stuck.value) stuck.value = false;
}

/* 只在展开期间跟踪滚动:收起时不需要判断,也不给消息列表挂常驻监听 */
watch(open, (v) => {
  detachStick();
  if (!v) return;
  nextTick(() => {
    const row = rowRef.value;
    if (!row) return;
    stickBox = scrollBox(row);
    stickBox?.addEventListener('scroll', onStickScroll, { passive: true });
    updateStuck();
  });
});

/** 工具条里第一个可见的调用(行首不应带分隔逗号) */
const firstVisibleKey = computed(() => {
  for (const t of stripItems.value) if (!hiddenKeys.value.has(t.key)) return t.key;
  return '';
});

/** 中文逗号分隔符宽度(全角标点,≈1em):伪元素量不到,只能按字号估算 */
const SEP_EM = 1;
/** 单条工具名的最大宽度(em),与 tailwind.css 里 .round-tool-chip 的 max-width 保持一致 */
const CHIP_MAX_EM = 12;

/** 一条 chip 左侧那组分隔(伪元素「，」+ chip 内 columnGap)的真实宽度。
 *  伪元素与工具名是 chip(inline-flex)里的两个 flex item,中间还有 gap-1 的间距,
 *  所以相邻两条工具名之间的实际空间 = 逗号宽 + gap(实测 11.5 字号下 15.5px)。
 *  首条可见(first-visible 去掉了伪元素)/ 已收起(stripped)的 chip 不带分隔。 */
function chipSepWidth(el: HTMLElement): number {
  if (el.classList.contains('first-visible') || el.classList.contains('stripped')) return 0;
  const cs = getComputedStyle(el);
  return (parseFloat(cs.fontSize) || 11.5) * SEP_EM + (parseFloat(cs.columnGap || '0') || 0);
}

/** 相邻两条都可见时的分隔宽度(取第一条 chip 的样式;没有 chip 时退回 strip 字号) */
function sepUnit(strip: HTMLElement): number {
  const first = stripItems.value[0];
  const el = first ? chipEls.get(first.key) : null;
  if (!el) return (parseFloat(getComputedStyle(strip).fontSize) || 11.5) * SEP_EM;
  const cs = getComputedStyle(el);
  return (parseFloat(cs.fontSize) || 11.5) * SEP_EM + (parseFloat(cs.columnGap || '0') || 0);
}

function sameSet(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) return false;
  for (const v of a) if (!b.has(v)) return false;
  return true;
}

/** 若干元素某些边的宽度合计(取不到按 0) */
function sumSides(el: HTMLElement | null, props: string[]): number {
  if (!el) return 0;
  const cs = getComputedStyle(el);
  return props.reduce((n, p) => n + (parseFloat(cs.getPropertyValue(p)) || 0), 0);
}

/** 量一条 chip 的宽度:能被量到就用「真实布局宽」,被收起(max-width:0)时退回 Range 取文本自然宽
 *  (实测:收起后元素矩形宽是 0,但文本的 Range 宽仍是自然宽)。两者取大,避免
 *  模板里插值两侧的空白让实际布局比 Range 宽出几像素,sum 刚好卡在边界上时被裁掉半条。 */
/** 量一条 chip 的「裸宽」——只算工具名本身,不含左侧伪元素「，」与 chip 内 gap。
 *  **这一点是关键**:getBoundingClientRect() 的宽度已经把伪元素逗号和 gap 算进去了
 *  (实测 11.5px 字号「读取文件」:element 宽 61.5,纯文本 46,差 15.5),而 layoutStrip /
 *  measureAvail 累加时还会按条数单独加分隔宽度 —— 若这里返回含分隔的宽度,就重复计数了,
 *  每条约高估 11px,3 条工具就够把一条 46px 的工具名整体挤掉(用户反馈「3 个调用只显示 2 个」)。
 *  收起的 chip(max-width:0)布局宽是 0,退回 Range 取文本自然宽。 */
function measureChip(el: HTMLElement): number {
  const range = document.createRange();
  range.selectNodeContents(el);
  const rangeW = range.getBoundingClientRect().width;
  const rectW = el.getBoundingClientRect().width - chipSepWidth(el);
  /* 工具名过长时 chip 自己会被 max-width:12em 截断,按截断后的宽度算,别高估 */
  const fontSize = parseFloat(getComputedStyle(el).fontSize) || 11.5;
  return Math.min(Math.max(rangeW, rectW), fontSize * CHIP_MAX_EM);
}

/** 气泡列的最大宽度(px):向上找第一个 max-width 为百分比的祖先(MessageItem 里的 max-w-[90%]),
 * 按它的父元素宽度换算成 px;找不到返回 Infinity(不设上限)。 */
function measureCapW(el: HTMLElement): number {
  let node: HTMLElement | null = el;
  for (let i = 0; node && i < 8; i++) {
    const mw = getComputedStyle(node).maxWidth;
    if (mw && mw.endsWith('%')) {
      const base = node.parentElement?.clientWidth ?? 0;
      if (base > 0) return (base * parseFloat(mw)) / 100;
    }
    node = node.parentElement;
  }
  return Infinity;
}

/** 卡片边框 + 卡片体内边距 + 工具行自身内边距合计:把「气泡列宽」换算成「工具行内容宽」。
 *  工具行用等量负外边距抵消了自身内边距(-mx-1.5 抵消 px-1.5),所以外边距要带符号计入:
 *  可用宽度 = 外层内容宽 - 边框 - 卡片内边距 - (内边距 + 负外边距)。 */
function measureInsets(el: HTMLElement): number {
  return (
    sumSides(el.closest('.ai-reply') as HTMLElement | null, ['borderLeftWidth', 'borderRightWidth']) +
    sumSides(el.closest('.ai-reply-body') as HTMLElement | null, ['paddingLeft', 'paddingRight']) +
    sumSides(el, ['paddingLeft', 'paddingRight', 'marginLeft', 'marginRight'])
  );
}

/** 工具条可用的内容宽度 = min(全部工具都显示时的自然宽, 气泡列宽度上限) - 同行其它元素 - 间距。
 *
 *  关键:这个值只由「自然宽」与「气泡列上限」决定,与「当前隐藏了谁」无关。
 *  气泡是内容自适应宽度(fit-content,上限 90%),若拿「当前行宽」去算可用宽度,隐藏旧工具会让
 *  气泡跟着变窄 → 可用宽度变小 → 又得隐藏更多,一路自激收缩到最后只剩一条(实测 7 条只显示 1~3 条)。 */
function measureAvail(row: HTMLElement, strip: HTMLElement): number {
  const cs = getComputedStyle(row);
  const gap = parseFloat(cs.columnGap || '0') || 0;
  let others = 0;
  let count = 0;
  for (const el of Array.from(row.children)) {
    count++;
    if (el !== strip) others += el.getBoundingClientRect().width;
  }
  /* 图标 / 执行态徽标 / 统计 / 箭头之间也要占间距,要从可用宽度里扣掉 */
  const gaps = gap * Math.max(0, count - 1);
  const sepW = sepUnit(strip);
  let stripNatural = 0;
  stripItems.value.forEach((t, i) => {
    const el = chipEls.get(t.key);
    stripNatural += (el ? measureChip(el) : 0) + (i > 0 ? sepW : 0);
  });
  const natural = others + gaps + stripNatural;
  const cap = measureCapW(row);
  const rowMax = Number.isFinite(cap) ? Math.min(natural, cap - measureInsets(row)) : natural;
  /* 可用宽度不能超过「全部工具都显示时的自然宽」:气泡未被列宽上限限制时本来就不用藏任何一条。
   *
   * 这里**绝对不能**再减一个「安全余量」:早先版本写成 `rowMax - others - gaps - 2`,
   * 而气泡未被列宽限制时 rowMax 就等于 natural(others + gaps + stripNatural),
   * 于是 avail 恒等于 stripNatural - 2 —— 而累加宽度总是 stripNatural > avail,
   * 结果就是「永远固定吞掉最早的那一条」;只有 1 条工具时更是被整个收起,行里只剩图标和
   * 「1 个工具调用」(点开却能看到那个工具)。测量用 Range 取文本自然宽,误差在亚像素级,
   * 真溢出 1px 也只会在 overflow:hidden 里被裁掉一丝,不需要用 2px 预扣来防。 */
  return Math.max(0, Math.min(stripNatural, rowMax - others - gaps));
}

/** 重新计算「哪些调用放得下」 */
function layoutStrip() {
  const row = rowRef.value;
  const strip = stripRef.value;
  if (!row || !strip) return;
  const items = stripItems.value;
  if (items.length === 0) {
    if (hiddenKeys.value.size) hiddenKeys.value = new Set();
    return;
  }
  const avail = measureAvail(row, strip);
  const sepW = sepUnit(strip);
  /* 从右往左累加:最新的一定留下,放不下的(更早的)整体收起,不会露出半个名字。
   *
   * 逗号数量要和实际渲染一致(见 .round-tool-chip + .round-tool-chip::before +
   * .first-visible::before{content:none}):k 条可见时正好 k-1 个「，」。
   * 所以每收下一条更靠左的,只在「右侧已经收下了别的条目」时才多算一个分隔符 ——
   * 早先按「下标 i>0」算,最左边那条被收起后仍按原来的下标多算一个分隔符,
   * 会再多误伤一条(看起来像「总是少一条」)。 */
  const hidden = new Set<string>();
  let sum = 0;
  let kept = 0;
  let blocked = false;
  const lastIdx = items.length - 1;
  for (let i = lastIdx; i >= 0; i--) {
    const el = chipEls.get(items[i].key);
    const w = (el ? measureChip(el) : 0) + (kept > 0 ? sepW : 0);
    /* 最新的一条无论如何都留着:极端窄宽下宁可被 overflow 裁掉一丝,也不要整行空着 */
    if (i === lastIdx) {
      sum += w;
      kept++;
      continue;
    }
    /* 一旦某条放不下,比它更早的统统收起(隐藏的永远是最前面的一段,不会中间空一条) */
    if (blocked || sum + w > avail) {
      hidden.add(items[i].key);
      blocked = true;
      continue;
    }
    sum += w;
    kept++;
  }
  if (!sameSet(hidden, hiddenKeys.value)) hiddenKeys.value = hidden;
}

/** 进场动画播完就摘掉类,避免下一次重渲染又播一遍 */
const onChipEnterEnd = (key: string) => {
  if (!enteringKeys.value.has(key)) return;
  const next = new Set(enteringKeys.value);
  next.delete(key);
  enteringKeys.value = next;
};

/** 工具序列变化:登记新 key(只有挂载之后新增的才播进场动画)+ 重算布局。
 * 进场动画只在流式回复期间播:历史气泡的段不会变,即便变(重挂载/布局重算)也不该再演一遍。 */
watch(
  () => stripItems.value.map((t) => t.key).join('|'),
  () => {
    const fresh: string[] = [];
    for (const t of stripItems.value) {
      if (seenKeys.has(t.key)) continue;
      seenKeys.add(t.key);
      fresh.push(t.key);
    }
    if (fresh.length && props.streaming) {
      const next = new Set(enteringKeys.value);
      fresh.forEach((k) => next.add(k));
      enteringKeys.value = next;
    }
    nextTick(layoutStrip);
  }
);

/** 右侧统计文字 / 执行态徽标的变化会改变工具条的可用宽度,跟着重算 */
watch(
  () => [metaText.value, liveState.value],
  () => nextTick(layoutStrip)
);

let ro: ResizeObserver | null = null;
onMounted(() => {
  stripItems.value.forEach((t) => seenKeys.add(t.key));
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(() => layoutStrip());
    if (rowRef.value) ro.observe(rowRef.value);
  }
  nextTick(layoutStrip);
});

onBeforeUnmount(() => {
  ro?.disconnect();
  ro = null;
  detachStick();
  chipEls.clear();
});
</script>

<template>
  <div ref="rootRef" class="round-block">
    <!-- 正文行:完整 markdown 正文(行尾不再挂耗时/速率统计,实时耗时改在气泡右下角外侧显示) -->
    <div v-if="bodySegs.length" class="round-body-row">
      <div class="round-body-main">
        <FinalAnswer
          v-for="b in bodySegs"
          :key="b.id"
          :seg="b"
          :pk="`rb-${b.id}`"
          plain
          :on-open-path="onOpenPath"
        />
      </div>
    </div>

    <!-- 工具调用概览行:一行装下本块(两段正文之间)的全部工具调用,最早在左、最新在右;
         工具条一行装得下多少条就显示多少条,放不下的更早调用才收起。整行可点开/收起本块详情。
         只要本块有工具调用就显示——包括「本轮还没有正文」的流式阶段:否则工具行被隐藏、
         执行态行又只在有进行中的段时出现,两者同时缺席时气泡内容区会瞬间变空。
         本块没有工具调用时整行不出现。 -->
    <div
      v-if="showTools"
      ref="rowRef"
      class="round-tools"
      :class="{ open, 'is-stuck': stuck }"
      role="button"
      tabindex="0"
      @click="toggle"
      @keydown.enter.prevent="toggle"
      @keydown.space.prevent="toggle"
    >
      <span class="round-tools-icon"><ToolIcon /></span>
      <span
        ref="stripRef"
        class="round-tool-strip"
        :class="{ 'no-anim': !streaming }"
      >
        <span
          v-for="t in stripItems"
          :key="t.key"
          :ref="(el) => setChipEl(t.key, el)"
          class="round-tool-chip"
          :class="{
            running: t.running,
            stripped: hiddenKeys.has(t.key),
            entering: enteringKeys.has(t.key),
            'first-visible': t.key === firstVisibleKey,
          }"
          @animationend.self="onChipEnterEnd(t.key)"
        >
          {{ t.name }}
          <span v-if="t.running" class="proc-spin" />
        </span>
      </span>
      <!-- 实时执行态:思考中 / 等待响应——与工具名一样用逗号分隔、文案主色高亮,后面跟三球波浪 -->
      <span v-if="liveState" class="round-tools-live" :class="{ 'no-sep': !firstVisibleKey }">
        <span class="round-tools-live-text">{{ liveState === 'thinking' ? '思考中' : '等待响应' }}</span>
        <WaveDots />
      </span>
      <span class="round-tools-meta">
        <span v-if="metaText">{{ metaText }}</span>
      </span>
      <StepChevronIcon class="round-tools-chevron" :class="{ 'is-open': open }" />
    </div>

    <!-- 执行态行:等待响应 / 思考中 / 工具执行中 / 输出中(本块没有工具行可承载执行态时) -->
    <div v-if="showStatus" class="round-status">
      <ProcessStatus
        :state="effState"
        :tools="toolNames"
        :running-idx="runningIdx"
        :tool-calls="toolSegs.length"
        :rounds="thinkSegs.length"
        :failed="failedCount"
        :elapsed="elapsed"
        :tok-rate="tokRate"
        :on-open="hasDetail ? toggle : undefined"
      />
    </div>

    <!-- 思考流预览:模型正在思考时,状态行下方跟一截实时思考正文。
         固定 3 行视口 + 句子级推进 + rAF 缓动滚动(文字缓缓上推,像字幕);
         工具执行 / 正文输出 / 回复完成后自动消失,不占后续空间 -->
    <div v-if="thinkPeek" ref="peekViewport" class="think-peek">{{ thinkPeek }}</div>

    <!-- 展开区:本轮思考过程 + 工具调用详情(未展开时完全不挂载) -->
    <div v-if="open" class="round-detail">
      <div class="process-steps">
        <component v-for="st in detailSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
      </div>
    </div>
  </div>
</template>
