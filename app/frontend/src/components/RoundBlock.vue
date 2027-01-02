<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import type { ProcessState, ProcessStep, Seg } from '../types';
import { SHOW_FILES_TOOL, pickLiveThink, runningSegment } from '../streamModel';
import { hasVisibleText } from '../utils/visibleText';
import { toolLabel } from '../utils/toolNames';
import {
  animateSizeFrom,
  bubbleBox,
  cancelHeight,
  captureSize,
  growHeight,
  shrinkHeight,
} from '../utils/layoutMorph';
import { AlertIcon, CheckIcon, StepChevronIcon, ToolIcon } from './icons';
import FinalAnswer from './FinalAnswer.vue';
import ProcessStatus from './ProcessStatus.vue';
import ThinkingStep from './ThinkingStep.vue';
import LiveToolList from './LiveToolList.vue';
import ToolStep from './ToolStep.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;
type ThinkSeg = Extract<Seg, { type: 'think' }>;

/**
 * 单轮回复块:正文 + 最近一批调用。流式时点行首拐角展开记录，结束后改用概览行。
 *
 * 本块没有工具调用时,概览行整行都不显示(不显示「N 段思考」之类的占位);正文行与
 * 概览行也都不显示耗时/tok/s——实时总耗时由气泡右下角外侧的统一位置承担。
 *
 * 思考过程:正在思考时展开的卡片落在气泡最下方,思考结束即收成正文前的一枚灯泡,
 * 它浮在正文首行左侧、与正文第一行同排(点开在原位展开全文);点击工具调用条所在行
 * → 在该轮下方内联展开本块过程详情(思考段 + 工具调用,按发生顺序逐条;思考段默认收起成一行头部)。
 * 块尾那张思考卡片只在折叠态出现:展开后详情区已经按发生顺序排好,再挂一份会把时间
 * 顺序打乱(夹在工具条与详情区之间)。
 * 展开区用 v-if 挂载、detailSteps 是懒求值的 computed,未展开时不渲染也不构建
 * 任何步骤节点——多轮长对话的气泡渲染压力主要来自这些隐藏步骤。
 */
const props = defineProps<{
  /** 本轮正文段(播放视图:分批播放时文本按播放进度截断) */
  bodySegs: Extract<Seg, { type: 'text' }>[];
  /** 本轮全部段(数据层口径:实时反映工具执行状态,不等播放进度) */
  segs: Seg[];
  /** 本轮思考段的播放视图(平滑播放时文本按播放进度逐字截断;缺省/空数组时用
   *  数据层整段文本)。思考正文不渲染 markdown,截断只是纯文本切片。 */
  thinkView?: Seg[];
  workHint?: string;
  /** 本轮仍在进行中(流式) */
  streaming: boolean;
  /** 流式已用时长文本(执行态行用) */
  elapsed?: string;
  /** 实时输出速率(token/秒;0 = 不显示) */
  tokRate: number;
  /** 正文内图片和链接按对话工作区解析。 */
  convId?: string;
}>();

/** 正文段(一轮通常一段;多段时按段序依次渲染) */
const bodySegs = computed(() => props.bodySegs);
// 播放视图的 open 包含尚未播完的旧段，光标只跟随数据层末尾的正文。
const cursorId = computed(() => {
  const last = props.segs[props.segs.length - 1];
  return props.streaming && last?.type === 'text' ? last.id : undefined;
});
/** 思考段(数据层:整段文本,用于「已结束的思考」合并成一枚灯泡)。
 *  只算有可见内容的段:模型常以 U+200B 之类不可见字符作空思考占位,
 *  trim() 判不掉,会把空思考计进段数、渲染成空灯泡。 */
const thinkSegs = computed<ThinkSeg[]>(() =>
  props.segs.filter((s): s is ThinkSeg => s.type === 'think' && hasVisibleText(s.text))
);
/** 思考段的播放视图(平滑播放:文本已按播放进度截断)。
 *  数据层的思考文本是「到达即全量」,直接渲染就会整块蹦出来;这里用它承载逐字揭示,
 *  同时它的 open 自带「播放中恒开」——思考段数据层已闭合、但文本还没播完时,
 *  卡片不会提前收成灯泡把尾巴吞掉。 */
const thinkViewSegs = computed<ThinkSeg[]>(() =>
  (props.thinkView ?? []).filter((s): s is ThinkSeg => s.type === 'think')
);

/* ---------- 思考过程:进行中就地展开,结束后收成一枚灯泡 ----------
 * 时间顺序永远是「思考 → 正文 → 工具调用」(模型串行执行),所以思考在气泡里只有一个稳定位置:
 *  - 正在思考(流式中最后一段思考还开着):展开的卡片落在气泡最下方——此刻它就是最新发生的动作,
 *    跟着它往下长,时间顺序一眼可读;
 *  - 思考结束(开始吐正文):卡片自动收起,变成本块正文首行左侧的一枚灯泡图标——它浮动在
 *    首行左侧、与正文第一行同排,不额外占一行(点开才在原位展开全文)。
 * 一块通常只有一段正文,块内的多段思考合并成同一枚灯泡,不让气泡被一列灯泡切碎。 */
/** 正在思考的那一段(思考结束或回复结束即变空)。
 *  判定收口在 streamModel.pickLiveThink:「本块数据层里最后到达的段就是这段思考」,
 *  正文取播放视图的截断文本(逐字流入)。只按播放视图的 open 判断会让上一段思考的卡片
 *  在播放游标追上之前一直挂着——那时下一轮请求早已发出、工具条已翻到「等待响应」。 */
const liveThink = computed<ThinkSeg | undefined>(() =>
  props.streaming ? pickLiveThink(props.segs, thinkViewSegs.value) : undefined
);
/** 已结束的思考:合并成一份文本,交给正文前的那枚灯泡。
 *  按 id(而不是对象引用)排除进行中的那段——它来自播放视图,与数据层不是同一个对象。 */
const doneThinkText = computed(() =>
  thinkSegs.value
    .filter((s) => s.id !== liveThink.value?.id)
    .map((s) => s.text.trim())
    .filter(Boolean)
    .join('\n\n')
);
/** 正文本块没有正文时,顶在正文位置的那段思考摘要:**只取本块第一段已结束的思考**。
 *
 *  不能沿用 doneThinkText(全部已结束思考拼接):本块会把「没有正文的轮次」并在一起
 *  (见 MessageItem 的切块规则),于是块里常有「思考 → 工具 → 思考 → 工具 …」好几段思考。
 *  全拼进来时,顶上那行摘要里塞的是所有轮次的推理(几万字),而工具条展开详情里这些思考
 *  又逐条列着 —— 读起来就是「工具调用栏里的思考被追加到顶上那一段里」。
 *  它顶替的是正文的位置,代表的是「想完就去调工具」的那一次推理,只该显示自己。 */
const previewThinkText = computed(() => {
  const live = liveThink.value?.id;
  for (const s of thinkSegs.value) {
    if (s.id === live) continue;
    const text = s.text.trim();
    if (text) return text;
  }
  return '';
});
/** 工具段(不含 show_files:展示附件由气泡尾部统一渲染) */
const toolSegs = computed(() =>
  props.segs.filter((s): s is ToolSeg => s.type === 'tool' && s.tool !== SHOW_FILES_TOOL)
);
/** 是否有可展开的过程内容(详情区 = 思考段 + 工具调用;入口是工具条,所以仍按工具段判断) */
const hasDetail = computed(() => toolSegs.value.length > 0);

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

/* ---------- 详情区的展开 / 收起过渡 ----------
 * 展开:展开区高度从 0 长出来(下方不再瞬间跳位),块内步骤逐条淡入上移
 *       (--i 由脚本写入,错峰上限 6 档,与过程折叠区同一套节奏)。
 * 收起:先钉住当前高度再过渡到 0、子项倒序淡出,动画播完才拆 DOM —— 直接用 v-if 拆掉会高度骤降。
 * 两个方向气泡宽度都会变(展开区的内容可能更宽),由 layoutMorph 的宽度过渡接管。
 * 减少动效时两段过渡全部跳过,退回瞬时切换(与过程折叠区一致)。 */
/** 收起动画进行中(过渡期间展开区仍挂载,工具行继续保持吸顶,不闪) */
const detailClosing = ref(false);
/** 展开区容器(量高度做高度过渡) */
const detailRef = ref<HTMLElement | null>(null);
/** 收起过渡总时长:与 .round-detail.closing 的 height 220ms 对齐。
 *  不用 transitionend 收尾:减少动效或零高度时那个事件不保证会来。 */
const DETAIL_CLOSE_MS = 260;
let detailCloseTimer = 0;
onBeforeUnmount(() => {
  window.clearTimeout(detailCloseTimer);
  window.clearTimeout(thinkCloseFallback);
  thinkCloseSeq++;
});

/** 给展开区里的步骤写错峰序号(展开 --i 正序淡入、收起 --o 倒序淡出) */
function markDetailSteps() {
  const box = detailRef.value;
  if (!box) return;
  const steps = Array.from(box.querySelectorAll<HTMLElement>('.process-steps > *'));
  steps.forEach((el, i) => {
    el.style.setProperty('--i', String(Math.min(i, 6)));
    el.style.setProperty('--o', String(Math.min(Math.max(steps.length - 1 - i, 0), 5)));
  });
}

const expandDetail = async () => {
  window.clearTimeout(detailCloseTimer);
  detailClosing.value = false;
  /* 展开会让气泡变宽:先记下旧尺寸,DOM 更新后过渡到新尺寸 */
  const bubble = bubbleBox(rootRef.value);
  const from = captureSize(bubble);
  open.value = true;
  await nextTick();
  markDetailSteps();
  /* 同一帧内(尚未绘制)把展开区压到 0 高再长出来,下方内容跟着平滑下移 */
  growHeight(detailRef.value, DETAIL_CLOSE_MS);
  animateSizeFrom(bubble, from);
};

const collapseDetail = () => {
  const box = detailRef.value;
  if (!box || detailClosing.value) return;
  detailClosing.value = true;
  /* 收起会让气泡变窄:先记下旧尺寸,拆掉 DOM 之后再过渡过去 */
  const bubble = bubbleBox(rootRef.value);
  const finish = () => {
    const from = captureSize(bubble);
    box.style.height = '';
    open.value = false;
    detailClosing.value = false;
    void nextTick().then(() => animateSizeFrom(bubble, from));
  };
  /* 高度收拢交给 layoutMorph(钉住当前高度 → 0,内部带强制 reflow;减少动效时直接收尾) */
  shrinkHeight(box, finish, DETAIL_CLOSE_MS);
};

/* ---------- 思考结束:卡片高度先收拢,再卸载 ----------
 * 思考一结束,liveThink 立刻变空,模板里那个 v-if 就把整张卡片拆掉 —— 高度瞬间归零,
 * 下方内容(正文 / 工具条)跟着骤跳,看着像闪了一下。ThinkingStep 内部那套「卡片→灯泡」
 * 的过渡在这里跑不起来:那一层是靠 props.streaming 变化驱动的,而本组件是直接把组件卸载。
 * 所以由这里接管:卡片多留一帧,按当时高度收到 0(下方内容被平滑推着上移),播完才真正卸载。 */
/** 收拢进行中(期间卡片仍挂载,用 closingThinkText 渲染) */
const thinkClosing = ref(false);
/** 收拢期间渲染的正文(liveThink 已空,只能自己留一份) */
const closingThinkText = ref('');
/** 收拢期间的卡片容器(量高度、做高度过渡) */
const thinkWrapRef = ref<HTMLElement | null>(null);
/** 收拢总时长:与详情区收起同一档 */
const THINK_CLOSE_MS = 260;
/** 收拢代际:新思考开始 / 展开详情 / 卸载时递增,让旧的收尾回调失效 */
let thinkCloseSeq = 0;
/** 收拢兜底定时器:高度过渡的回调万一没来(过渡期间元素被替换/中断),
 *  卡片会永久停在「进行中」形态(无头部可点、收不起来),这里到点强制收尾 */
let thinkCloseFallback = 0;

/** 立刻结束进行中的收拢(展开详情、卸载时用):作废旧回调并还原内联样式 */
function endThinkClose() {
  if (!thinkClosing.value) return;
  thinkCloseSeq++;
  window.clearTimeout(thinkCloseFallback);
  thinkCloseFallback = 0;
  cancelHeight(thinkWrapRef.value);
  thinkClosing.value = false;
  closingThinkText.value = '';
}

watch(liveThink, (now, prev) => {
  /* 新一轮思考开始:作废进行中的收拢,卡片照常渲染 */
  if (now) {
    endThinkClose();
    return;
  }
  if (!prev) return;
  const text = prev.text;
  if (!hasVisibleText(text)) return;
  const seq = ++thinkCloseSeq;
  closingThinkText.value = text;
  thinkClosing.value = true;
  /* 兜底:高度过渡的回调若没来(元素在过渡期间被替换、气泡被重挂载等),
   * 卡片会永久停在「进行中」形态——它没有头部可点,用户手动也收不起来。
   * 到点无条件收尾,最多比正常路径晚一点点。 */
  window.clearTimeout(thinkCloseFallback);
  thinkCloseFallback = window.setTimeout(() => {
    if (seq !== thinkCloseSeq || !thinkClosing.value) return;
    cancelHeight(thinkWrapRef.value);
    thinkClosing.value = false;
    closingThinkText.value = '';
  }, THINK_CLOSE_MS + 200);
  void nextTick().then(() => {
    if (seq !== thinkCloseSeq) return;
    const wrap = thinkWrapRef.value;
    /* 收拢期间详情区打开了(closing 分支不渲染),或者本块已切到别的形态:直接收尾 */
    if (!wrap) {
      window.clearTimeout(thinkCloseFallback);
      thinkClosing.value = false;
      closingThinkText.value = '';
      return;
    }
    const box = bubbleBox(rootRef.value);
    /* 卸载卡片会让气泡变窄(卡片比正文宽时)、高度也会差出几个像素(外边距 /
     * 块尾那枚灯泡),这两步由 layoutMorph 的列过渡吸收 */
    shrinkHeight(
      wrap,
      () => {
        if (seq !== thinkCloseSeq) return;
        window.clearTimeout(thinkCloseFallback);
        const from = captureSize(box);
        thinkClosing.value = false;
        closingThinkText.value = '';
        void nextTick().then(() => animateSizeFrom(box, from, { height: true }));
      },
      THINK_CLOSE_MS
    );
  });
});

const toggle = () => {
  /* 收起过渡进行中(260ms)内不再接受点击:此刻高度已被脚本钉住,重开会与过渡打架 */
  if (!hasDetail.value || detailClosing.value) return;
  /* 思考收拢途中点开详情:卡片马上要让位给时间线,先把它收尾掉,免得两套过渡打架 */
  endThinkClose();
  /* 切换前先让外层滚动容器锁住当前滚动位置(事件名与 MessageList 约定一致)。
   * 详情一次插入可达上千 px,不锁的话浏览器滚动锚定与列表的「跟随底部 / 高度补测校正」
   * 会把视口挪走——表现为「点开详情后视口跳到中间」,而不是「从工具条下方往下展开」。 */
  scrollBox(rootRef.value)?.dispatchEvent(new CustomEvent('felix-detail-toggle'));
  if (open.value) collapseDetail();
  else void expandDetail();
};

// 以实际出现的工具段为界，等待下一次响应或思考时不清空上一批结果。
const batch = computed(() => {
  const tools = toolSegs.value;
  let i = tools.length - 1;
  while (i > 0 && (tools[i - 1].round ?? 0) === (tools[i].round ?? 0)) i--;
  return tools.slice(i);
});

// 只显示当前动作，不把命令正文或编辑内容带到摘要中。
const interrupted = computed(() => toolSegs.value.some(s => s.status === 'interrupted'));
const activity = computed(() => {
  if (!props.streaming || !open.value) return '';
  const active = batch.value.filter(s => s.status === 'running');
  if (active.length > 1) return `正在执行 ${active.length} 项操作`;
  const s = active[0];
  if (!s) {
    const last = props.segs[props.segs.length - 1];
    if (last?.type === 'think' && last.open) return '思考中';
    return last?.type === 'text' && last.open ? '' : '等待响应';
  }
  const label = s.label || toolLabel(s.tool);
  return /^(读取|编辑|写入|搜索|执行|列出|读图|等待|加载|压缩|派出|重试|向你|展示)/.test(label)
    ? `正在${label}` : `正在调用 ${label}`;
});
/** 概览行只在本块真的有工具调用时出现:没有工具调用就连这一行都不显示 */
const showTools = computed(() => toolSegs.value.length > 0);

/** 失败/被拒绝的工具调用数 */
const failedCount = computed(
  () => toolSegs.value.filter((s) => s.status === 'error' || s.status === 'denied').length
);

// 正常流式状态下，行首拐角代替独立标题；异常时保留醒目的历史入口。
const useHistoryCorner = computed(() => props.streaming && !failedCount.value && !interrupted.value);

/* ---------- 本轮进行中的状态行(尚未有正文时显示) ---------- */
/** 本轮最后仍在进行的段 */
const runningSeg = computed(() => runningSegment(props.segs));

const state = computed<ProcessState>(() => {
  if (props.segs.length === 0) return 'waiting';
  const s = runningSeg.value;
  if (!s) return 'done';
  if (s.type === 'tool') return 'tools';
  if (s.type === 'think') return 'thinking';
  return 'output';
});

/** 执行态行(等待 / 思考中 / 工具执行中 / 输出中)是否显示:
 * 本块已有工具调用时由工具列表自己表达执行态(运行行高光),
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
    /* 思考段逐条列出、但默认收起成一行头部:折叠态的灯泡只给「立刻想看」,
     * 翻记录时在这里点开看全文——详情区是时间线,十几段思考全铺开会把工具调用挤散 */
    if (s.type === 'think') {
      /* 空思考(含只用零宽字符占位的)不列入时间线 */
      if (!hasVisibleText(s.text)) continue;
      out.push({
        key: `think-${s.id}`,
        comp: ThinkingStep,
        props: { text: s.text, streaming: false, detail: true, compact: true },
      });
      continue;
    }
    /* 正文已在卡片正文区渲染;展示附件由气泡尾部渲染 */
    if (s.type === 'text') continue;
    if (s.tool === SHOW_FILES_TOOL) continue;
    /* 工具逐条展示(与上方工具条一一对应,顺序一致):点开某条看它的参数与结果 */
    out.push({ key: `tool-${s.id}`, comp: ToolStep, props: { seg: s, compact: true } });
  }
  return out;
});


const rowRef = ref<HTMLElement | null>(null);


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

onBeforeUnmount(detachStick);
</script>

<template>
  <div ref="rootRef" class="round-block">
    <!-- 正文行:完整 markdown 正文(行尾不再挂耗时/速率统计,实时耗时改在气泡右下角外侧显示)。
         本块已结束的思考收成一枚灯泡,就放在正文行内部:它浮在首行左侧、与正文第一行同排
         (不单独占一行,正文其余行仍顶格,与工具条对齐);点开则在原位展开全文。
         块里还没有正文时(正文尚未开始)灯泡暂落块尾——那些推理紧挨着工具调用发生,
         放到工具条上方会把时间顺序倒过来;正文一出现它就回到正文之前。 -->
    <div v-if="bodySegs.length" class="round-body-row">
      <ThinkingStep v-if="doneThinkText" :text="doneThinkText" :streaming="false" />
      <div class="round-body-main">
        <FinalAnswer
          v-for="b in bodySegs"
          :key="b.id"
          :seg="b"
          :pk="`rb-${b.id}`"
          :show-cursor="cursorId === b.id"
          plain
          :conv-id="convId"
        />
      </div>
    </div>

    <!-- 本块没有正文、但思考已经结束(模型想完直接调工具):把思考收成「灯泡 + 一行截断正文」
         顶在正文的位置——工具条在上、思考摘要在下,读起来就是「先想了这些,再去调工具」;
         点开原位展开全文。这是首轮回复最常见的形态,灯泡若落在工具条下方会离它所解释的
         内容太远,顺序也反了。 -->
    <div
      v-else-if="previewThinkText && !open && !detailClosing"
      class="round-body-row round-think-preview-row"
    >
      <ThinkingStep :text="previewThinkText" :streaming="false" preview />
    </div>

    <div v-else-if="workHint && showTools && !liveThink" class="round-work-hint" role="status">
      {{ workHint }}
    </div>

    <!-- 流式时不在实时列表上方重复显示标题。历史中有异常时保留提示入口。 -->
    <div
      v-if="showTools && (open || !useHistoryCorner)"
      ref="rowRef"
      class="round-tools"
      :class="{ open, 'is-stuck': stuck }"
      role="button"
      :aria-expanded="open"
      :title="open ? '收起调用记录' : '查看全部调用记录'"
      tabindex="0"
      @click="toggle"
      @keydown.enter.prevent="toggle"
      @keydown.space.prevent="toggle"
    >
      <span class="round-tools-icon flex items-center justify-center" aria-hidden="true">
        <ToolIcon v-if="streaming" />
        <AlertIcon v-else-if="failedCount || interrupted" :class="{ 'text-error': failedCount }" />
        <CheckIcon v-else />
      </span>
      <span v-if="streaming && !open && batch.length < toolSegs.length" class="truncate tabular-nums">本轮 {{ batch.length }} 次 · 共 {{ toolSegs.length }} 次调用</span>
      <span v-else class="truncate tabular-nums">{{ toolSegs.length }} 次调用</span>
      <span v-if="activity" class="tool-highlight round-tools-live-text truncate" :title="activity">{{ activity }}</span>
      <span v-if="failedCount" class="shrink-0 text-error">· {{ failedCount }} 次失败</span>
      <span v-if="interrupted" class="shrink-0">· 已中断</span>
      <StepChevronIcon class="round-tools-chevron" :class="{ 'is-open': open }" />
    </div>

    <LiveToolList v-if="showTools && !open && !detailClosing" :tools="toolSegs" :batch="batch"
      :streaming="streaming" :history-entry="useHistoryCorner" @history="toggle" />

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

    <!-- 块尾的思考(气泡最下方——此刻它是最新发生的动作,时间顺序思考 → 正文 → 工具依次往下长):
         正在思考时是展开的卡片,已结束且本块还没有正文时是那枚灯泡。
         工具条展开时整块不渲染:展开区里已经按发生顺序把思考与工具交替排在正确位置,
         这里再挂一份就成了「工具条 → 思考卡片 → 展开区」,时间顺序全乱;
         折叠态没别的地方可放,才落在这里。 -->
    <template v-if="!open && !detailClosing">
      <!-- 思考刚结束:卡片留住一帧,高度按当时尺寸收到 0,播完才卸载(见脚本 thinkClosing) -->
      <div v-if="thinkClosing" ref="thinkWrapRef" class="round-think-closing">
        <ThinkingStep :text="closingThinkText" :streaming="true" after-body />
      </div>
      <ThinkingStep v-else-if="liveThink" :text="liveThink.text" :streaming="true" after-body />
    </template>

    <!-- 展开区:思考段 + 工具调用详情(未展开时完全不挂载)。
         收起时先播过渡(高度收拢 + 子项倒序淡出),动画结束才拆掉 DOM,两个方向的高度变化都是连续的。 -->
    <div
      v-if="open || detailClosing"
      ref="detailRef"
      class="round-detail"
      :class="{ closing: detailClosing }"
    >
      <div class="process-steps">
        <component v-for="st in detailSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
      </div>
    </div>
  </div>
</template>
