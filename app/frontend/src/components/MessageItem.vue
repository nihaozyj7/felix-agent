<script setup lang="ts">
import { ref, computed, inject, nextTick, onBeforeUnmount, onMounted, watch } from 'vue';
import { mascotWaitingKey, useMascot } from '../composables/useMascot';
import { type FelixActivity, peekFrame } from '../utils/felixActivity';
import UserAvatar from './UserAvatar.vue';
import type { AttachmentBatch, ChatMessage, GuideNote, ProcessStep, Seg } from '../types';
import { copyText } from '../utils/clipboard';
import { animateSizeFrom, bubbleBox, captureSize, growHeight, shrinkHeight } from '../utils/layoutMorph';
import { avgTokRate, fmtTokRate } from '../utils/speed';
import { formatDuration, formatHms, replyElapsedMs } from '../utils/duration';
import { SHOW_FILES_TOOL, legacyToSegments, segmentsToFullText } from '../streamModel';
import {
  AlertIcon,
  CheckIcon,
  CopyIcon,
  EditIcon,
  FileIcon,
  FolderIcon,
  ForkIcon,
  LayersIcon,
  RefreshIcon,
  RestoreIcon,
  SpeedIcon,
  ClockIcon,
  StepChevronIcon,
  StopIcon,
  TrashIcon,
} from './icons';
import { workHint } from '../utils/workHint';
import LoopPanel from './LoopPanel.vue';
import RoundBlock from './RoundBlock.vue';
import GuideLine from './GuideLine.vue';
import LogoMark from './LogoMark.vue';
import Attachments from './Attachments.vue';
import ActButton from './ActButton.vue';
import ContextMenu from './ContextMenu.vue';
import type { ContextMenuItem } from '../types';
import { hasVisibleText } from '../utils/visibleText';
import { useImageThumbs } from '../composables/useImageThumbs';

/* 旧结构消息(text/think/steps)的段转换缓存:同一条消息的段序列会被 segs / 复制等多处
 * 读取,缓存后只转换一次(msg 流式更新时对象整体替换,WeakMap 随之失效,不会读到旧数据)。
 * 打开大对话时省掉大量重复切片与数组拷贝。 */
const legacyCache = new WeakMap<ChatMessage, Seg[]>();
function legacySegs(msg: ChatMessage): Seg[] {
  let cached = legacyCache.get(msg);
  if (!cached) {
    cached = legacyToSegments(msg);
    legacyCache.set(msg, cached);
  }
  return cached;
}

type ToolSeg = Extract<Seg, { type: 'tool' }>;
type ThinkSeg = Extract<Seg, { type: 'think' }>;

const props = defineProps<{
  convId: string;
  msg: ChatMessage;
  activity: FelixActivity | null;
  /** 流式回复的渲染播放速率(字符/秒) */
  streamRate: number;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0 = 不显示) */
  tokRate: number;
  /** 当前流式回复的「当前速度」(token/秒,本次请求最近几秒的实时速率;0 = 此刻没在输出)。
   *  气泡右下角信息行显示,没有值时显示占位「~」 */
  liveTokRate: number;
  onSaveAttachment: (path: string) => void;
  /** 打开文件所在位置(工作区外交付文件用) */
  onRevealAttachment: (path: string) => void;
  onReadAttachment: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  /** 回退到此回复:截断其后对话,并把工作区代码回退到该回复完成时的版本 */
  onRevertHere: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  /** 打开编辑回复的弹层(编辑表单在 App 层,避免虚拟滚动卸载消息时丢草稿) */
  onStartEdit: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  /** 继续:本轮回复被中断/停止后,接着已有的内容继续生成 */
  onContinue: (convId: string, msgId: string) => void;
  onOpenPath: (path: string, external?: boolean) => void;
  /** 是否为最新一条消息:只有最新一轮的中断才提供「继续」按钮(历史中断视为已过期) */
  canResume?: boolean;
  /** 是否播放入场动画:只有「真正新到达」的消息才播。
   *  虚拟滚动把占位块切回真实节点(向上翻页回填历史)时也必须为 false,
   *  否则消息每重新挂载一次就重播一次 msg-in,看起来就是气泡闪一下。 */
  enterAnim?: boolean;
}>();

/* 用户附图缩略图:按路径懒加载(结果在 composables/useImageThumbs 里跨实例缓存) */
const msgImages = computed(() => props.msg.images);
const thumbs = useImageThumbs(msgImages);

/* 渲染段序列:播放中(streaming)优先用 App 层生成的播放视图 msg.view(截断文本 +
 * 段展开状态);否则用数据 segments(全量);旧数据(text/think/steps)渲染时转换 */
const segs = computed<Seg[]>(() => {
  const msg = props.msg;
  if (msg.view && msg.streaming) return msg.view;
  if (msg.segments && msg.segments.length > 0) return msg.segments;
  return legacySegs(msg);
});

/* 数据段序列(状态行 / 统计 / 过程弹层用):直接反映 Go 端实时到达状态,不随播放
 * 进度滞后——播放视图会把工具段排到正文播完之后才显示,状态行若跟视图会丢失
 * 「正在执行的工具名 + 转圈」,弹层也会缺正在排队的步骤。 */
const dataSegs = computed<Seg[]>(() => {
  const msg = props.msg;
  if (msg.segments && msg.segments.length > 0) return msg.segments;
  return legacySegs(msg);
});

/* 展示附件段(show_files 带附件):平铺在卡片内容末尾 */
const showSegs = computed(() =>
  segs.value.filter(
    (s): s is ToolSeg => s.type === 'tool' && s.tool === SHOW_FILES_TOOL && !!s.attachments?.length
  )
);


/** 本次回复已用时长(自请求开始起计,每秒刷新)
 * 锚点优先取消息自带的 startedAt(数据层,请求发出时写入):虚拟滚动会卸载/重挂
 * 消息组件,若按组件挂载时刻计时,滚动一下耗时就归零重来。旧数据没有 startedAt
 * 时退化为「本次挂载时刻」兜底。 */
const elapsedMs = ref(0);
let elapsedTimer: number | undefined;
let fallbackStart = 0;
const tickElapsed = () => {
  elapsedMs.value = replyElapsedMs({
    elapsedMs: props.msg.elapsedMs,
    startedAt: props.msg.startedAt ?? fallbackStart,
    streaming: props.msg.streaming,
  });
};
watch(
  () => props.msg.streaming,
  (on) => {
    if (elapsedTimer !== undefined) {
      window.clearInterval(elapsedTimer);
      elapsedTimer = undefined;
    }
    if (!on) {
      /* 流式结束(完成/中断):耗时已由 App 层定格并写回消息,这里同步一次显示 */
      tickElapsed();
      return;
    }
    fallbackStart = Date.now();
    tickElapsed();
    elapsedTimer = window.setInterval(tickElapsed, 1000);
  },
  { immediate: true }
);
onBeforeUnmount(() => {
  if (elapsedTimer !== undefined) window.clearInterval(elapsedTimer);
});
const elapsedText = computed(() =>
  elapsedMs.value < 1000 ? '' : formatDuration(elapsedMs.value, true)
);

/** 气泡右下角的耗时文案:紧凑秒表读数「9:14:3」(用户指定形态),与 RoundBlock 状态行
 * 用的 elapsedText(自然语言「1 分 20 秒」)分开 */
const elapsedFullText = computed(() => formatHms(elapsedMs.value));

/** 气泡右下角的速率文案(用户指定口径):
 *  - 回复中 = **当前这次模型请求**的平均速度 = 已传输的输出 token ÷ 首字至今的秒数
 *    (播放器计量,工具循环里的多轮请求各算各的)。流式中的分子 = 字符单位 × 该模型的
 *    换算比例(配置项 wrc-token-ratio,每轮请求结束用真实 completionTokens 逐轮配对学习),
 *    请求结束那一刻直接用真实 completionTokens 定稿;
 *  - **不主动退回占位「~」**:本次请求结束(该轮 usage 到达)、模型停在工具里时,
 *    继续显示上一次测到的读数,只有播放器算出「真的变了」的新值才更新
 *    (用户要求:别一停就变「~」,也别每 500ms 跳一下);
 *    只有这条回复一次都没测到过速度(还在等首字)时才是「~」;
 *  - 整轮完全结束(stats 已落定)= 总平均速度 = 真实 completionTokens ÷ 后端总耗时
 *    (含工具执行时间,与状态行 tok/s 同一口径,重启后依然显示);没有 stats(中断/报错/
 *    旧数据)时沿用本次会话测到的最后一个读数。
 *
 *  sticky 快照放组件内:liveTokRate 由 App 按对话给出(不同对话可同时流式,各写各的槽位),
 *  这里只在 streaming 时吸收它 —— 气泡收尾后 stats 才是权威口径。 */
const lastLiveRate = ref(0);
watch(
  () => [props.msg.streaming, props.liveTokRate] as const,
  ([streaming, r]) => {
    if (streaming && r > 0 && Number.isFinite(r)) lastLiveRate.value = r;
  },
  { immediate: true }
);
const rateText = computed(() => {
  const show = (r: number): string => fmtTokRate(r) || '~';
  if (props.msg.streaming) return lastLiveRate.value > 0 ? show(lastLiveRate.value) : '~';
  const st = props.msg.stats;
  const avg = st ? avgTokRate(st.completionTokens, st.totalMs) : 0;
  if (avg > 0) return show(avg);
  return lastLiveRate.value > 0 ? show(lastLiveRate.value) : '~';
});


/* ---------- 按正文切块:每块交给 RoundBlock(正文 + 工具调用条 + 内联详情) ----------
 * agent 回复由多轮工具循环组成,但并非每轮都有正文(常常是「思考 → 一堆工具 → 正文」)。
 * 气泡里以「正文」为界分块:一段正文开一块,该正文之后直到下一段正文之前的全部工具调用
 * (可能横跨多个没有正文的轮次)统统归入本块,由那条工具调用条一行为它们做概览;
 * 第一段正文之前的过程单独成块(只有工具条)。点开才内联挂载思考与工具详情,
 * 未展开的内容完全不渲染,长对话气泡的渲染压力由此下降。 */
/** 段所属轮次(Go 端 round=0 因 omitempty 不下发,按 0 处理) */
const roundOf = (s: Seg): number => s.round ?? 0;

/* ---------- 引导按投递时刻插回段序 ----------
 * 引导是「回复进行中投递的纠错消息」,投递那一刻模型往往正在跑某个工具。
 * 早先统一画在气泡末尾,因果顺序被抹平了(读起来像「所有工具跑完用户才纠正」)。
 * 这里按时间戳把它插回段序:插在「投递时刻之前最后一个工具段」之后——思考段/正文段
 * 没有时间戳,工具段是唯一可用的锚点,而引导本来就都发生在某次工具执行期间或之后。
 * 段数组本身即时间序,这里只做插入,从不重排既有段(round 是渲染辅助字段,历史数据可能不可靠,
 * 全局排序会把远处的段拎回来重排,正文与工具条因此错位)。 */
type FlowToken = { seg: Seg } | { guide: GuideNote };

const flowTokens = computed<FlowToken[]>(() => {
  const segs = dataSegs.value;
  const guides = props.msg.guides ?? [];
  if (guides.length === 0) return segs.map((seg) => ({ seg }));
  /* 每条引导的落点用「段下标」表达(after = 插在该段之后,-1 = 插在序列开头)。
   * 必须同时看前后两个方向:只按「ts >= 本工具段起始」判断的话,一条紧随其后的引导
   * 会被插到更早的工具段后面(遍历到早段时把后续引导一并吐出去),顺序就反了。 */
  const slots = guides.map((g) => {
    let last = -1; // 最后一个起始时刻 ≤ 引导时刻的工具段
    let first = -1; // 第一个有时间戳的工具段(引导比它们都早时的落点基准)
    for (let i = 0; i < segs.length; i++) {
      const s = segs[i];
      if (s.type !== 'tool' || typeof s.ts !== 'number') continue;
      if (first < 0) first = i;
      if (typeof g.ts === 'number' && s.ts <= g.ts) last = i;
    }
    if (last >= 0) return { guide: g, after: last };
    if (first >= 0) return { guide: g, after: first - 1 };
    /* 本轮还没有任何工具段:只能排在已有内容之后 */
    return { guide: g, after: segs.length - 1 };
  });
  const byAfter = new Map<number, GuideNote[]>();
  for (const s of slots) {
    const arr = byAfter.get(s.after) ?? [];
    arr.push(s.guide);
    byAfter.set(s.after, arr);
  }
  const out: FlowToken[] = [];
  for (const g of byAfter.get(-1) ?? []) out.push({ guide: g });
  for (let i = 0; i < segs.length; i++) {
    out.push({ seg: segs[i] });
    for (const g of byAfter.get(i) ?? []) out.push({ guide: g });
  }
  return out;
});

/** 分块:块边界 = 一条引导 / 一个「过程轮次」的开头。
 *  开新块只看一条:这一轮写了正文,且上一块里已经跑过过程性工具(show_files 不算——它是交付)。
 *  末块因此永远是「最后一次干活之后的叙述」:最后一段正文前面若还挂着一串工具调用,
 *  那些工具连同正文一起留在过程区折叠,收起态露出来的才是真正的结论,
 *  而不是「一句铺垫 + 十几个调用条」;反过来,紧跟在交付卡片后的收尾补句没有过程工具,
 *  仍与上一块并成一块(不会只剩一句「已附上,双击即可」)。
 *  没有正文的轮次并块(旧数据/纯正文回复无 round → 单块)。
 *  引导单独成一项——它之前的块到此为止,之后的内容另起一块,在引导下方继续长。
 *  工具调用条的数量不由这里管,「为什么会有几百个调用挤在一行」的正确解法是让模型每轮都写
 *  正文(见 提示词文件 base 片段 的「工具使用约定」),只在这里按数量硬拆,拆出来的块
 *  没有正文可当标题,反而更难读。
 *  segs 是数据层口径(工具执行状态实时,不等播放进度)。 */
type RoundRow = { kind: 'round'; key: string; textIds: string[]; segs: Seg[] };
type GuideRow = { kind: 'guide'; key: string; guide: GuideNote };
type FlowRow = RoundRow | GuideRow;

/** 段所属的轮次序号(按段序 run-length:相邻且同 round 的段同号)。
 *  不能拿 round 号做全局映射——round 是渲染辅助字段,历史数据里可能重复(续写撞名曾把
 *  旧工具段的 round 改写成新请求的值),同一个 round 号可能在段序里出现两处。 */
const segEntryIndex = computed<Map<Seg, number>>(() => {
  const map = new Map<Seg, number>();
  let idx = -1;
  let prev: number | null = null;
  for (const s of dataSegs.value) {
    const r = roundOf(s);
    if (prev === null || prev !== r) idx++;
    prev = r;
    map.set(s, idx);
  }
  return map;
});

/** 哪些轮次里出现过正文(只算有可见内容的正文段:空白/零宽字符占位的正文段
 *  不算正文,否则会给它切出一块并渲染成一行空气泡) */
const entryHasText = computed<Set<number>>(() => {
  const set = new Set<number>();
  const idxOf = segEntryIndex.value;
  for (const s of dataSegs.value) {
    if (s.type === 'text' && hasVisibleText(s.text)) set.add(idxOf.get(s) ?? -1);
  }
  return set;
});

const flowBlocks = computed<FlowRow[]>(() => {
  const out: FlowRow[] = [];
  let cur: RoundRow | null = null;
  /** 上一段的轮次序号(null = 上一项是引导或还没开始,下一段必然开启新块) */
  let prevEntry: number | null = null;
  /** 当前块里是否已跑过过程性工具(show_files 是交付,不算过程) */
  let curHasProcess = false;
  const entryOf = segEntryIndex.value;
  const withText = entryHasText.value;
  for (const tk of flowTokens.value) {
    if ('guide' in tk) {
      cur = null;
      prevEntry = null;
      curHasProcess = false;
      const g = tk.guide;
      out.push({ kind: 'guide', key: `gd-${g.ts ?? g.time}-${out.length}`, guide: g });
      continue;
    }
    const s = tk.seg;
    const e = entryOf.get(s) ?? -1;
    const startsEntry = prevEntry === null || prevEntry !== e;
    prevEntry = e;
    /* 切块必须在「轮次边界」上判定,不能按「遇到正文段」判定:一轮常以思考段开头,
     * 思考段到达时这一轮会不会有正文还不知道;若在那里就把轮次消费掉,等正文段真正到达时
     * 已不满足边界条件,于是整轮的正文与它之后的全部工具段被并进上一块——
     * 表现就是「每段思考+正文都渲染在同一块里,工具调用条全挤到气泡末尾」。 */
    /* 切块只看一件事:这一轮有正文,且上一块里已经跑过过程性工具。
     * 于是末块永远是「最后一次干活之后的叙述」——若最后一段正文前面还挂着一串工具调用,
     * 那些工具连同正文一起留在过程区折叠,收起态露出来的才是真正的结论;
     * 反过来,紧跟在交付(show_files)后面的收尾补句没有过程工具,仍与上一块并成一块。 */
    if (!cur || (startsEntry && withText.has(e) && curHasProcess)) {
      /* key 用块序号:round 可能重复出现(被污染/被续写复用),不能当唯一键 */
      cur = { kind: 'round', key: `blk-${out.length}`, textIds: [], segs: [] };
      curHasProcess = false;
      out.push(cur);
    }
    cur.segs.push(s);
    if (s.type === 'text' && hasVisibleText(s.text)) cur.textIds.push(s.id);
    if (s.type === 'tool' && s.tool !== SHOW_FILES_TOOL) curHasProcess = true;
  }
  return out;
});

/** 块的正文段:取播放视图里的同 id 正文段(文本按播放进度截断) */
function bodyOf(textIds: string[]): Extract<Seg, { type: 'text' }>[] {
  if (textIds.length === 0) return [];
  const ids = new Set(textIds);
  return segs.value.filter(
    (s): s is Extract<Seg, { type: 'text' }> => s.type === 'text' && ids.has(s.id)
  );
}

/** 块的思考段:取播放视图里的同 id 思考段(平滑播放时文本按播放进度截断)。
 *  交给 RoundBlock 渲染「进行中的思考卡片」,让思考正文也和正文一样逐字流入——
 *  否则思考会在一个 delta 里整块蹦出来(用户感知就是「一顿一顿」)。
 *  不在播放中(无播放视图)时返回空数组,由 RoundBlock 回落到数据层。 */
function thinkViewOf(blockSegs: Seg[]): Seg[] {
  if (!props.msg.streaming || !props.msg.view) return [];
  const ids = new Set(blockSegs.filter((s) => s.type === 'think').map((s) => s.id));
  if (ids.size === 0) return [];
  return segs.value.filter((s) => s.type === 'think' && ids.has(s.id));
}

/** 块内是否有可展示的工具调用(show_files 的附件由气泡尾部渲染,不算) */
const blockHasTool = (segs: Seg[]) => segs.some((s) => s.type === 'tool' && s.tool !== SHOW_FILES_TOOL);

/** 渲染项:round 块(正文 + 工具条)或一条引导行,按真实发生顺序混排 */
type DisplayGroup =
  | { kind: 'guide'; key: string; guide: GuideNote }
  | { kind: 'round'; key: string; bodySegs: Extract<Seg, { type: 'text' }>[]; segs: Seg[] };

/** 渲染分组:等待首字时(还没有任何段)给一个空块,让气泡里能显示「正在等待回复」。
 * 思考过程由块内正文前那枚灯泡承担,所以「只有思考」的块同样有可视内容,不能过滤;
 * 引导行本身永远可见。真正没有可视内容的只有「空块」(段还没有到达)。 */
const displayGroups = computed<DisplayGroup[]>(() => {
  const all: DisplayGroup[] = flowBlocks.value.map((b) =>
    b.kind === 'guide'
      ? b
      : { kind: 'round', key: b.key, bodySegs: bodyOf(b.textIds), segs: b.segs }
  );
  const visible = all.filter(
    (g) =>
      g.kind === 'guide' ||
      g.bodySegs.length > 0 ||
      blockHasTool(g.segs) ||
      g.segs.some((s) => s.type === 'think' && hasVisibleText(s.text))
  );
  if (visible.length > 0) return visible;
  if (!props.msg.streaming) return [];
  /* 全被过滤掉(例如本块只有思考段):流式中仍保留一块,用来承载执行态行 */
  const last = all[all.length - 1];
  if (last && last.kind === 'round') return [{ ...last, bodySegs: [] }];
  return [{ kind: 'round', key: 'blk-empty', bodySegs: [], segs: [] }];
});

/** 回复卡片是否有内容区:等待首字时也有一行执行态,故看渲染分组 */
const hasBody = computed(() => displayGroups.value.length > 0 || attachSteps.value.length > 0);

/* ---------- 过程折叠:收起态只留最后一组(正在进行的内容 / 最终结论) ----------
 * 一轮回复会按正文切成好几组(每组 = 正文 + 工具调用条),已经走完的那几组用户通常不会回看:
 * 收起态只渲染最后一组,更早的组连 DOM 都不建(长回复的渲染开销主要就来自这些隐藏块),
 * 想翻前面的过程再点开;展开后入口黏在滚动容器顶部,随时能收回去。
 * 两个方向都带过渡:展开时插入的组逐条淡入上移;收起先淡出、把折叠区高度收拢到 0,
 * 动画播完才真正拆掉 DOM,所以两个方向都不会出现高度骤变。 */
/** 收起态(默认):只渲染最后一组 */
const folded = ref(true);
/** 收起动画进行中:先播完过渡再移除 DOM */
const foldClosing = ref(false);
/** 可折叠的组数(除最后一组外) */
const foldCount = computed(() => Math.max(0, displayGroups.value.length - 1));
/** 是否有可折叠的过程:只有一组时整条入口都不出现 */
const foldable = computed(() => foldCount.value > 0);
/** 折叠区里的组:除最后一组外都是「已经走完的过程」 */
const foldedGroups = computed(() => displayGroups.value.slice(0, -1));
/** 收起态保留的那一组:最后一组即正在进行的过程 / 整轮的最终结论 */
const lastGroup = computed(() => displayGroups.value[displayGroups.value.length - 1]);

/* 只在首块直接调用工具时占位。看整条回复的数据段,不等播放游标追上。 */
const showWorkHint = computed(() => {
  if (!props.msg.streaming || displayGroups.value.length !== 1) return false;
  const segs = dataSegs.value;
  return blockHasTool(segs) && !segs.some(s => (s.type === 'think' || s.type === 'text') && hasVisibleText(s.text));
});
const { visible: showMascot, animated } = useMascot();
const frame = computed(() => peekFrame(props.activity));
const pending = inject(mascotWaitingKey, null);
const waiting = computed(() => props.msg.streaming ? pending?.value : undefined);
const hintText = computed(() => {
  if (waiting.value === 'form') return '等待你补充信息…';
  if (waiting.value === 'approval') return '等待你确认操作…';
  return workHint(props.msg.id);
});
/** 折叠入口文案:展开/收起两态都用它。
 *  早先展开态改成「收起过程」,两段文案字数不同,入口宽度来回差几十 px、气泡也跟着收放,
 *  展开收起看起来一抖一抖;现在文案与下面的 meta 在两态完全一致,唯一的视觉变化只有箭头翻转
 *  (箭头朝上 = 已展开,再点收起,与块内工具条的表现一致)。 */
const foldLabel = computed(() => `前面 ${foldCount.value} 段过程`);

/** 折叠区里的工具调用统计:入口右侧的 meta。口径与块内工具条相同(排除 show_files 的附件行) */
const foldTools = computed(() => {
  let total = 0;
  let failed = 0;
  for (const g of foldedGroups.value) {
    if (g.kind !== 'round') continue;
    for (const s of g.segs) {
      if (s.type !== 'tool' || s.tool === SHOW_FILES_TOOL) continue;
      total += 1;
      if (s.status === 'error' || s.status === 'denied') failed += 1;
    }
  }
  return { total, failed };
});

/** 入口 meta:折叠区里的工具调用数(+ 失败数)。
 *  这条入口原来只有「前面 N 段过程」几个字,下面一整段过程被藏起来却看不出藏了什么,
 *  行看着空荡;补上调用数后,收起态也能看出「前面这段过程干了不少活」。
 *  两态都显示同一份统计,宽度不随状态切换变化。 */
const foldMeta = computed(() => {
  const { total, failed } = foldTools.value;
  const parts: string[] = [];
  if (total > 0) parts.push(`${total} 个工具调用`);
  if (failed > 0) parts.push(`${failed} 个失败`);
  return parts.join(' · ');
});
/** 气泡内容区根元素(找外层滚动容器用) */
const replyRef = ref<HTMLElement | null>(null);
/** 折叠区容器(仅展开态存在:量高度做收起过渡) */
const foldSlotRef = ref<HTMLElement | null>(null);
/** 收起过渡的总时长:与 tailwind.css 里 .fold-slot.closing 的 height 220ms + 子项错峰淡出对齐,
 * 脚本按它收尾(不用 transitionend:减少动效或零高度时那个事件不保证会来) */
const FOLD_CLOSE_MS = 260;
let foldCloseTimer = 0;
onBeforeUnmount(() => window.clearTimeout(foldCloseTimer));

/** 外层滚动容器(滚动锁事件派给它) */
function scrollParentEl(): HTMLElement | null {
  let n: HTMLElement | null = replyRef.value?.parentElement ?? null;
  while (n) {
    const oy = getComputedStyle(n).overflowY;
    if (oy === 'auto' || oy === 'scroll') return n;
    n = n.parentElement;
  }
  return null;
}

/** 展开过程:折叠区高度从 0 长出来(下方内容跟着平滑下移),插入的组交给 CSS 逐条淡入
 *  (--i 是插入后按顺序写进去的序号,用来错峰) */
async function expandFold() {
  window.clearTimeout(foldCloseTimer);
  foldClosing.value = false;
  /* 一次性插入上千 px 内容:先让外层滚动容器锁住当前滚动位置(事件名与 MessageList 约定一致),
   * 否则浏览器的滚动锚定与列表的补高校正会把视口挪走 */
  scrollParentEl()?.dispatchEvent(new CustomEvent('felix-detail-toggle'));
  /* 展开会让气泡变宽:先记下旧尺寸,DOM 更新后过渡到新尺寸 */
  const bubble = bubbleBox(replyRef.value);
  const from = captureSize(bubble);
  folded.value = false;
  await nextTick();
  const slot = foldSlotRef.value;
  if (!slot) return;
  /* 同一帧内(尚未绘制)把折叠区压到 0 高再长出来,下方内容跟着平滑下移 */
  /* absorbGap:折叠区前后各有一条 6px 的父级 flex gap,展开时它们要跟着一起出现,
   * 否则展开收尾那一刻下方内容会先被两条 gap 顶一下 */
  growHeight(slot, FOLD_CLOSE_MS, true);
  animateSizeFrom(bubble, from);
  const total = foldedGroups.value.length;
  [...slot.children].forEach((el, i) => {
    const h = el as HTMLElement;
    /* 错峰最多排到第 6 档:组数再多也不会有一条条排队等下去的感觉 */
    h.style.setProperty('--i', String(Math.min(i, 6)));
    /* 收起时倒序淡出(贴着最后一组的先走),同样限个上限 */
    h.style.setProperty('--o', String(Math.min(Math.max(total - 1 - i, 0), 5)));
  });
}

/** 收起过程:量出当前高度钉住 → 过渡到 0,淡出播完再真正移除 DOM */
function collapseFold() {
  if (foldClosing.value) return;
  const slot = foldSlotRef.value;
  if (!slot) {
    folded.value = true;
    return;
  }
  foldClosing.value = true;
  /* 收起会让气泡变窄:先记下旧尺寸,拆掉 DOM 之后再过渡过去 */
  const bubble = bubbleBox(replyRef.value);
  let from = captureSize(bubble);
  /* 高度收拢交给 layoutMorph(钉住当前高度 → 0,内部带强制 reflow) */
  /* absorbGap:折叠区收成 0 高后,它前后的两条 flex gap 也会随 DOM 一起消失;
   * 由负 margin 在同一段过渡里吃掉,收尾那一帧下方内容才不会突然上跳 */
  shrinkHeight(
    slot,
    () => {
      /* 折叠区与末组之间那条分隔线跟着 folded 一起消失,这段位移没有区域能承担,
       * 交给气泡列自己的高度过渡吸收(不收的话收尾会跳 7px) */
      from = captureSize(bubble);
      folded.value = true;
      foldClosing.value = false;
      foldCloseTimer = 0;
      void nextTick().then(() => animateSizeFrom(bubble, from, { height: true }));
    },
    FOLD_CLOSE_MS,
    true
  );
}

/** 入口点击:收起方向走 collapseFold(延迟移除),展开方向走 expandFold */
function toggleFold() {
  if (!folded.value) {
    collapseFold();
    return;
  }
  void expandFold();
}

const attachBatches = (seg: ToolSeg): AttachmentBatch[] => [
  {
    group: seg.attachments![0].group || '',
    intro: seg.attachments![0].intro || '',
    files: seg.attachments!,
  },
];

/** 展示附件(show_files 带附件)平铺在卡片内容末尾 */
const attachSteps = computed<ProcessStep[]>(() =>
  showSegs.value.map((s) => ({
    key: `attach-${s.id}`,
    comp: Attachments,
    props: {
      batches: attachBatches(s),
      onSave: props.onSaveAttachment,
      onReveal: props.onRevealAttachment,
      onRead: props.onReadAttachment,
      onReadInlineHtml: props.onReadInlineHtml,
      onOpen: (path: string) => props.onOpenPath(path, true),
      onSaveFolder: props.onSaveFolder,
    },
  }))
);

/* ---------- 复制 / 编辑 ---------- */
const copied = ref(false);

const handleCopy = () => {
  /* 复制全文:正文段(含 --- 分隔);旧消息回退 msg.text */
  copyText(segmentsToFullText(segs.value) || props.msg.text || '')
    .then(() => {
      copied.value = true;
      window.setTimeout(() => (copied.value = false), 1500);
    })
    .catch(() => undefined);
};

/* ---------- 右键菜单 ----------
 * 气泡内右键接管 WebView2 默认菜单,弹出的项与气泡下方操作按钮一一对应
 * (顺序也一致),直接复用同一批回调:用户消息 3 项、AI 消息 6 项。 */
const ctxOpen = ref(false);
const ctxX = ref(0);
const ctxY = ref(0);
/** 右键时气泡内是否有选中的文本:有的话菜单多一项「复制选中文本」
 *  (原生菜单被接管后,选中一段再右键只能复制整条了) */
const ctxSel = ref('');

const onBubbleContextMenu = (e: MouseEvent) => {
  e.preventDefault();
  const sel = window.getSelection();
  let text = '';
  if (sel && sel.rangeCount > 0 && !sel.isCollapsed) {
    const node = sel.anchorNode;
    const host = e.currentTarget instanceof Node ? e.currentTarget : null;
    if (node && host && (host === node || host.contains(node))) text = sel.toString();
  }
  ctxSel.value = text.trim() ? text : '';
  ctxX.value = e.clientX;
  ctxY.value = e.clientY;
  ctxOpen.value = true;
};

const handleCopySelection = () => {
  const text = ctxSel.value;
  if (!text) return;
  copyText(text)
    .then(() => {
      copied.value = true;
      window.setTimeout(() => (copied.value = false), 1500);
    })
    .catch(() => undefined);
};

const ctxItems = computed<ContextMenuItem[]>(() => {
  const copy: ContextMenuItem = { key: 'copy', label: copied.value ? '已复制' : '复制', onSelect: handleCopy };
  /* 有选区时置顶一项「复制选中文本」,「复制」退第二项(整条消息) */
  const head: ContextMenuItem[] = ctxSel.value
    ? [{ key: 'copy-sel', label: '复制选中文本', onSelect: handleCopySelection }]
    : [];
  if (props.msg.role === 'user') {
    return [
      ...head,
      copy,
      { key: 'delete', label: '删除', danger: true, onSelect: () => props.onDeleteMsg(props.convId, props.msg.id) },
      { key: 'reanswer', label: '重新回答', onSelect: () => props.onReanswer(props.convId, props.msg.id) },
    ];
  }
  return [
    ...head,
    copy,
    { key: 'regenerate', label: '重新生成', onSelect: () => props.onRegenerate(props.convId, props.msg.id) },
    {
      key: 'revert',
      label: '回退到此回复',
      onSelect: () => props.onRevertHere(props.convId, props.msg.id),
    },
    { key: 'fork', label: '分叉到新对话', onSelect: () => props.onFork(props.convId, props.msg.id) },
    { key: 'edit', label: '编辑', onSelect: startEdit },
    { key: 'delete', label: '删除', danger: true, onSelect: () => props.onDeleteMsg(props.convId, props.msg.id) },
  ];
});

/* 编辑改为弹层(App 层单例):这里只把当前正文交上去,不再维护内联表单状态 */
const startEdit = () => {
  props.onStartEdit(props.convId, props.msg.id, props.msg.text || '');
};

/* ---------- 中断提示(异常中断 / 用户主动停止) ---------- */
/** 详情展开状态(默认收起:错误原文可能很长) */
const interruptOpen = ref(false);

/* ---------- 引导(回复进行中投递的纠错消息) ----------
 * 默认单行溢出截断,点一行展开全文(展开态换行显示、带时间)。
 * 展开状态按分组 key 记:引导已按投递时刻插进段序,下标不再稳定。 */
const guideOpen = ref<Record<string, boolean>>({});
const toggleGuide = (key: string) => {
  guideOpen.value = { ...guideOpen.value, [key]: !guideOpen.value[key] };
};

/* ---------- 入场动画 ----------
 * 只在「本条消息刚到达」时播一次 msg-in。播放结束就把标记清掉:
 * 虚拟滚动向上翻页会把已滚出窗口的消息卸载、并在重新进入窗口时挂载,
 * 若动画类常驻,每次回填都会重播一遍,表现为新加载的气泡闪一下。 */
const enterAnim = ref(props.enterAnim === true);
let enterTimer = 0;
onMounted(() => {
  if (!enterAnim.value) return;
  enterTimer = window.setTimeout(() => (enterAnim.value = false), 260);
});
onBeforeUnmount(() => {
  if (enterTimer) window.clearTimeout(enterTimer);
});
</script>

<template>
  <!-- 用户消息 -->
  <div v-if="msg.role === 'user'" class="group flex flex-row-reverse gap-2.5 max-w-full" :class="{ 'animate-[msg-in_0.2s_ease]': enterAnim }" :id="`msg-${msg.id}`" :data-mid="msg.id" @contextmenu="onBubbleContextMenu">
    <UserAvatar class="mt-0.5" role="img" aria-label="用户" />
    <div class="max-w-[90%] min-w-0 flex flex-col gap-1 items-end">
      <div v-if="msg.images && msg.images.length" class="msg-thumbs">
        <button
          v-for="img in msg.images"
          :key="img.path"
          class="msg-thumb"
          :title="`${img.name}(点击用默认程序打开)`"
          @click="onOpenPath(img.path)"
        >
          <img v-if="thumbs[img.path]" :src="thumbs[img.path]" :alt="img.name" draggable="false" />
          <span v-else>{{ img.name }}</span>
        </button>
      </div>
      <div v-if="msg.files && msg.files.length" class="flex flex-wrap gap-2 justify-end">
        <button
          v-for="f in msg.files"
          :key="f.path"
          class="inline-flex items-center gap-1.5 max-w-56 h-7 px-2 rounded border border-border bg-sidebar text-text text-[11px] hover:border-status"
          :title="`${f.path}(点击用默认程序打开)`"
          @click="onOpenPath(f.path)"
        >
          <FolderIcon v-if="f.isDir" class="flex-none" />
          <FileIcon v-else class="flex-none" />
          <span class="truncate">{{ f.name }}</span>
        </button>
      </div>
      <div class="bubble user">{{ msg.text }}</div>
      <div class="flex items-center gap-2 px-1 self-start">
        <span
          v-if="msg.guide"
          class="text-[10px] leading-none px-1 py-0.5 rounded border border-border text-text-secondary"
          title="这条消息是在回复进行中投递的引导:没有打断对话,模型下一次请求时读到了它"
        >引导</span>
        <span class="text-[10px] tracking-[0.02em] text-text-secondary px-1">{{ msg.time }}</span>
        <div class="flex flex-wrap items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
          <ActButton :label="copied ? '已复制' : '复制'" :title="copied ? '已复制' : '复制'" :on-click="handleCopy">
            <CheckIcon v-if="copied" />
            <CopyIcon v-else />
          </ActButton>
          <ActButton label="删除" title="删除" danger :on-click="() => onDeleteMsg(convId, msg.id)">
            <TrashIcon />
          </ActButton>
          <ActButton label="重答" title="重新回答" :on-click="() => onReanswer(convId, msg.id)">
            <RefreshIcon />
          </ActButton>
        </div>
      </div>
    </div>
  </div>

  <!-- AI 消息 -->
  <div v-else class="group flex gap-2.5 max-w-full" :class="{ 'animate-[msg-in_0.2s_ease]': enterAnim }" :id="`msg-${msg.id}`" :data-mid="msg.id" @contextmenu="onBubbleContextMenu">
    <div v-if="!showMascot" class="mt-0.5 size-7 shrink-0"><LogoMark /></div>
    <!-- 内容列:本身不限宽,正文气泡与操作行同属这一列,宽度自适应内容(w-fit):
     *  - 下限 = 操作行(时间戳 + 6 个带字按钮 + 耗时统计)的自然宽。操作行与正文是
     *    同一 flex 列的兄弟块,fit-content 取两者 max-content 的较大值,按钮永远单行不换行;
     *  - 上限 = 90%(max-w-[90%]),长正文/宽表格仍能占满 90%。
     *  即「不是固定 90% 宽」,短回复收窄到刚好包住按钮行,长回复才顶到 90%。 -->
    <div class="flex-1 min-w-0 flex flex-col gap-1" :class="{ 'with-peek': showMascot }">
      <!-- 在变形容器外搭住气泡上沿，展开时不会被裁切，长回复随气泡滚出，不遮正文。 -->
      <span v-if="showMascot" :key="frame" role="img" aria-label="Felix" class="felix-peek"
        :class="{ 'face-change': animated && activity }"
        :style="{ backgroundPosition: `${frame % 3 * 50}% ${Math.floor(frame / 3) * 50}%` }" />
      <!-- layout-morph:气泡列的宽度由内容 fit-content 撑开,展开/收起时宽度只能在这一层按像素过渡 -->
      <div class="w-fit max-w-[90%] min-w-0 flex flex-col gap-1.5 layout-morph">
        <!-- 回复卡片:一个 AI 回复 = 一张卡片,内容按「正文」切块排列:
         * 每块 = 正文行(完整 markdown)+ 一行工具调用条(该正文之后、
         * 下一段正文之前的所有工具调用汇总);点工具行才在该块下方内联展开
         * 思考过程与工具详情(未展开不渲染)。 -->
        <!-- 无内容(整轮直接被中断/报错)时不画空气泡,只留下方提示条 -->
        <div v-if="hasBody" class="ai-reply">
          <div
            ref="replyRef"
            class="ai-reply-body"
            :class="{ 'has-process-fold': foldable, 'fold-open': foldable && !folded }"
          >
            <!-- 过程折叠入口:与工具调用条同款的一行(整行可点)。收起态点它展开前面更早的组,
                 展开态黏在滚动容器顶部,随时可以收回;sticky 只在气泡范围内生效,滑出气泡自然解除。 -->
            <button
              v-if="foldable"
              type="button"
              class="round-tools process-fold"
              :class="{ open: !folded }"
              :aria-expanded="!folded"
              :title="folded ? '展开前面更早的过程' : '收起前面的过程'"
              @click="toggleFold"
            >
              <span class="round-tools-icon"><LayersIcon /></span>
              <span class="process-fold-text">{{ foldLabel }}</span>
              <span v-if="foldMeta" class="round-tools-meta">{{ foldMeta }}</span>
              <StepChevronIcon class="round-tools-chevron" />
            </button>

            <!-- 前面更早的组:收起态连 DOM 都不建(长回复的渲染开销主要就来自这些隐藏块)。
                 展开时逐条淡入;收起时先播淡出、把高度收拢到 0,动画结束才真正拆掉,所以两个
                 方向的高度变化都是连续的。 -->
            <div
              v-if="!folded"
              ref="foldSlotRef"
              class="fold-slot"
              :class="{ closing: foldClosing }"
            >
              <template v-for="(grp, gi) in foldedGroups" :key="grp.key">
                <div v-if="gi > 0" class="round-sep" />
                <GuideLine
                  v-if="grp.kind === 'guide'"
                  :guide="grp.guide"
                  :open="!!guideOpen[grp.key]"
                  :on-toggle="() => toggleGuide(grp.key)"
                />
                <RoundBlock
                  v-else
                  :body-segs="grp.bodySegs"
                  :segs="grp.segs"
                  :think-view="thinkViewOf(grp.segs)"
                  :streaming="false"
                  :elapsed="elapsedText || undefined"
                  :tok-rate="tokRate"
                  :conv-id="convId"
                  :on-open-path="onOpenPath"
                />
              </template>
              <!-- 折叠区与末组之间的分隔线放在槽内末位:它随折叠区一起被高度裁掉,
                   不会在收起动画收尾、DOM 被移除的那一帧单独消失(那会跳「一条线 + 两条 gap」)。 -->
              <div class="round-sep" />
            </div>
            <!-- 最后一组(正在进行的内容 / 最终结论):收起态下是唯一内容,展开态下是末尾那段。
                 它常驻不重挂载,过渡期间只是被上方的折叠区推上推下,固有不闪跳。 -->
            <GuideLine
              v-if="lastGroup && lastGroup.kind === 'guide'"
              :guide="lastGroup.guide"
              :open="!!guideOpen[lastGroup.key]"
              :on-toggle="() => toggleGuide(lastGroup.key)"
            />
            <RoundBlock
              v-else-if="lastGroup"
              :work-hint="showWorkHint ? hintText : undefined"
              :body-segs="lastGroup.bodySegs"
              :segs="lastGroup.segs"
              :think-view="thinkViewOf(lastGroup.segs)"
              :streaming="!!msg.streaming"
              :elapsed="elapsedText || undefined"
              :tok-rate="tokRate"
              :conv-id="convId"
              :on-open-path="onOpenPath"
            />

            <LoopPanel :segments="segs" :streaming="!!msg.streaming" />
            <!-- 展示附件(show_files):任何轮次的都平铺在卡片内容末尾,不被折叠隐藏 -->
            <component v-for="st in attachSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
          </div>
        </div>
        <!-- 中断提示条(气泡下方):异常中断 / 用户主动停止 / 应用被关闭 →
         * 常驻一行提示 + 查看详情(展开错误全文);「继续」在一切「回复没跑完」的
         * 中断上都提供(调用出错、用户停止、应用被关闭),重发被中断的那次请求,
         * 已完成的工具轮次原样保留;正常结束(done)不产生 interrupt,故无按钮。
         * 按钮只挂在最新一条消息上(canResume):更早的中断视为已过期,只留提示痕迹 -->
        <div
          v-if="msg.interrupt"
          class="msg-interrupt edge-bar"
          :class="{ stopped: msg.interrupt.kind === 'stopped' }"
        >
          <div class="msg-interrupt-head">
            <span class="msg-interrupt-icon">
              <StopIcon v-if="msg.interrupt.kind === 'stopped'" />
              <AlertIcon v-else />
            </span>
            <span class="msg-interrupt-text">{{ msg.interrupt.message }}</span>
            <div class="msg-interrupt-acts">
              <button
                v-if="msg.interrupt.detail"
                class="msg-interrupt-btn"
                :title="interruptOpen ? '收起错误详情' : '查看错误详情'"
                @click="interruptOpen = !interruptOpen"
              >
                {{ interruptOpen ? '收起详情' : '查看详情' }}
              </button>
              <button
                v-if="canResume && (msg.interrupt.kind === 'error' || msg.interrupt.kind === 'stopped')"
                class="msg-interrupt-btn primary"
                title="重发被中断的那次请求:已完成的工具步骤保留,只重做被中断的一轮"
                @click="() => onContinue(convId, msg.id)"
              >
                <RefreshIcon />
                <span>继续</span>
              </button>
            </div>
          </div>
          <pre v-if="interruptOpen" class="msg-interrupt-detail">{{ msg.interrupt.detail }}</pre>
        </div>
        <!-- 操作行:与正文同属自适应宽度列,它决定了列的宽度下限(按钮单行排开不换行);
         * 不在正文宽度内再撑开,耗时统计因此紧贴气泡右缘 -->
        <div class="flex items-center gap-2 px-1">
          <!-- 状态与时间共用固定宽度，切换动作时不挤动操作按钮和气泡。 -->
          <span class="w-[7.2em] shrink-0 whitespace-nowrap text-[10px] tracking-[0.02em] text-text-secondary px-1" :title="`Felix · ${msg.time}`">
            <span v-if="activity" class="text-link" role="status">{{ activity.label }}</span>
            <template v-else>Felix · {{ msg.time }}</template>
          </span>
          <div class="flex flex-wrap items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
            <ActButton :label="copied ? '已复制' : '复制'" :title="copied ? '已复制' : '复制'" :on-click="handleCopy">
              <CheckIcon v-if="copied" />
              <CopyIcon v-else />
            </ActButton>
            <ActButton label="重新生成" title="重新生成" :on-click="() => onRegenerate(convId, msg.id)">
              <RefreshIcon />
            </ActButton>
            <ActButton
              label="回退"
              title="回退到此回复:删除其后的对话,代码回到这条回复时的状态"
              :on-click="() => onRevertHere(convId, msg.id)"
            >
              <RestoreIcon />
            </ActButton>
            <ActButton label="分叉" title="分叉到新对话" :on-click="() => onFork(convId, msg.id)">
              <ForkIcon />
            </ActButton>
            <ActButton label="编辑" title="编辑" :on-click="startEdit">
              <EditIcon />
            </ActButton>
            <ActButton label="删除" title="删除" danger :on-click="() => onDeleteMsg(convId, msg.id)">
              <TrashIcon />
            </ActButton>
          </div>
          <div class="flex-1"></div>
          <!-- 气泡右下角外侧的信息行:回复中与结束后**同一个样式、同一个位置**——
                速率(实时速度,没在输出/已结束时是占位「~」)+ 耗时(紧凑读数 9:14:3)。
                整行只在「正在回复」或「这条回复有过耗时记录」时出现:更早期的旧消息没有
                elapsedMs,只留一个孤零零的「~」没有意义 -->
          <span
            v-if="msg.streaming || elapsedMs > 0"
            class="reply-elapsed"
          >
            <span class="reply-stat"><SpeedIcon />{{ rateText }}</span>
            <span class="reply-stat"><ClockIcon />{{ elapsedFullText }}</span>
          </span>
        </div>
      </div>
    </div>
  </div>

  <!-- 气泡右键菜单:与气泡下方操作按钮一一对应,复用同一批回调 -->
  <ContextMenu :open="ctxOpen" :x="ctxX" :y="ctxY" :items="ctxItems" @close="ctxOpen = false" />
</template>

<style scoped>
.with-peek { position: relative; padding-top: 34px; }
.felix-peek {
  position: absolute;
  z-index: 1;
  left: 12px;
  top: -8px;
  width: 64px;
  height: 48px;
  background: url('../assets/felix-peek.webp') no-repeat;
  background-size: 300% 300%;
  pointer-events: none;
}
.face-change { transform-origin: bottom; animation: settle .26s var(--ease-out-soft); }
@keyframes settle { from { transform: scale(.9); } }
</style>