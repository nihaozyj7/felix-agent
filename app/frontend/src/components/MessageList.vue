<script setup lang="ts">
import { ref, computed, inject, watch, reactive, nextTick, onMounted, onBeforeUnmount } from 'vue';
import { mascotWaitingKey } from '../composables/useMascot';
import { felixActivity, felixResult, idleFace } from '../utils/felixActivity';
import FelixActivityDock from './FelixActivityDock.vue';
import type { ChatMessage } from '../types';
import MessageItem from './MessageItem.vue';

const props = defineProps<{
  convId: string;
  messages: ChatMessage[];
  /** 当前是否有流式回复在接收(自动滚动跟随仅流式期间生效) */
  streaming: boolean;
  /**
   * 用户发送新消息时的显式对齐信号:{ id: 本次 AI 占位消息 id, seq: 自增序号 }。
   *
   * 为什么需要显式信号:判断「用户是否刚发送」不能靠「消息数组变长且含 user 消息」——
   * 历史对话是启动后后台异步 LoadConversation 批量注入的,那一刻同样是「变长且含 user」,
   * 于是被误判成发送,把视口顶到对话的第 2 条(第一条 AI 回复)上,看起来就是「没打开到底」。
   * 改用父组件在真正发送时设置的信号,历史注入与自己回落到底彻底分开。
   * 用 seq(而非 id)作为 watch 源:连续两次对齐到同一条消息也能触发。
   */
  alignTarget?: { id: string; seq: number } | null;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0 = 不显示) */
  tokRate: number;
  /** 当前流式回复的「当前速度」(token/秒,本次请求最近几秒的实时速率;0 = 此刻没在输出) */
  liveTokRate: number;
  onSaveAttachment: (path: string) => void;
  /** 打开文件所在位置(工作区外交付文件用) */
  onRevealAttachment: (path: string) => void;
  onReadAttachment: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  /** 回退到此回复(截断其后对话 + 代码回到该版本) */
  onRevertHere: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  /** 打开编辑回复的弹层(App 层单例) */
  onStartEdit: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  /** 继续:中断/异常的回复丢弃半截内容、复用完整上下文重跑本轮 */
  onContinue: (convId: string, msgId: string) => void;
  onOpenPath: (path: string, external?: boolean) => void;
}>();

const containerRef = ref<HTMLDivElement | null>(null);
const innerRef = ref<HTMLDivElement | null>(null);

/* 当前阅读位置(下标)上报给父组件:右侧的对话位置指示器(ChatNavRail)据此画「已读/当前」刻度。
 * 口径见下方 activeIndex 的说明(视口在整段内容里的相对位置)。 */
const emit = defineEmits<{ (e: 'progress', index: number): void }>();

/* ---------- 滚动跟随 ----------
 * 自动跟随不依赖 watch(messages)(布局变化发生在一帧之后,表现就是「有延迟」),
 * 改用 ResizeObserver 直接监听内容区尺寸:内容一长高就在同一帧滚到底。
 *  - 用户主动上滑(wheel up / touchmove / 拖滚动条)→ 取消跟随
 *  - 滚回底部附近 → 恢复跟随
 *  - 发送新消息 / 切换对话 → 强制打开跟随并滚到底 */
let follow = false;
/* 收敛式滚动进行中:期间不改动跟随状态(程序化滚动产生的 scroll 事件不代表用户意图) */
let settling = false;
/* 用户主动展开/收起「本轮详情」时锁定的滚动位置(px)。
 * 详情一次插入可达上千 px:不锁的话 ResizeObserver 的「跟随到底」与 measure 的高度补测校正
 * 会把视口挪到别处(表现为「点开详情后视口跳到中间」)。锁定期间 RO 每次把视口按回原位,
 * 用户一旦自己滚动(或轮播/触摸)就立刻解除。 */
let holdTop: number | null = null;
/** 锁定期间上一次的内容高度与「高度未变」的连续帧数(布局稳定后自动解锁) */
let holdH = 0;
let holdStable = 0;
/** 锁定期间最多钉住多少帧(~2s):流式内容持续长高时也不能无限期占着视口 */
const HOLD_MAX_FRAMES = 120;
let holdFrames = 0;

/* 是否位于底部:用于显示「滚动到底部」悬浮按钮 */
const atBottom = ref(true);
const lastMessage = computed(() => props.messages[props.messages.length - 1]);

// 头像与返回按钮共用一份状态；上翻时尾消息可能被虚拟列表卸载，收尾计时留在列表层。
const waiting = inject(mascotWaitingKey, null);
const running = computed(() => lastMessage.value?.role === 'ai' && !!lastMessage.value.streaming);
const result = ref<ReturnType<typeof felixResult> | null>(null);
watch([() => props.convId, () => lastMessage.value?.id, running], ([conv, id, live], [prevConv, prevId, wasLive]) => {
  result.value = conv === prevConv && id === prevId && wasLive && !live ? felixResult(lastMessage.value) : null;
});
watch([result, atBottom], ([finished, bottom], _, onCleanup) => {
  if (!bottom || !finished) return;
  const timer = window.setTimeout(() => { result.value = null; }, 2800);
  onCleanup(() => window.clearTimeout(timer));
});
// 只对工作姿势防抖，不延迟返回按钮的文字、待确认提示或收尾。按图片地址监听，
// 同一姿势下的流式增量和工具文案变化不会反复重置计时。
const FACE_DEBOUNCE_MS = 800;
const liveActivity = computed(() => running.value ? felixActivity(lastMessage.value, waiting?.value) : null);
const workFace = ref(idleFace);
watch([() => props.convId, () => lastMessage.value?.id, () => liveActivity.value?.face],
  ([conv, id, face], [prevConv, prevId], onCleanup) => {
    if (!face || conv !== prevConv || id !== prevId) workFace.value = idleFace;
    if (!face || waiting?.value || face === workFace.value) return;
    const timer = window.setTimeout(() => { workFace.value = face; }, FACE_DEBOUNCE_MS);
    onCleanup(() => window.clearTimeout(timer));
  }, { immediate: true });
const activity = computed(() => {
  const live = liveActivity.value;
  if (!live) return result.value;
  return waiting?.value ? live : { face: workFace.value, label: live.label };
});

/* 注:模板仍接收 streaming(父组件用于别的判断),但「是否跟随」不再依赖它,
 * 完全由视口向上位移 / wheel / touchmove 这些明确的用户意图决定。 */

/* 「继续」只属于最新一轮:中断提示条作为历史痕迹常驻,但按钮只挂在最后一条消息上。
 * 之前的中断视为已过期(用户此时可能已经发了新消息、换了话题,重发旧请求没有意义)。 */
const resumeMsgId = computed(() => lastMessage.value?.id ?? '');

/* ---------- 虚拟滚动(气泡多时不卡顿) ----------
 * 卡顿主因是 DOM 规模(每条消息都要跑 markdown/行内解析并挂载几十个节点),
 * OVERSCAN 像素内的消息,其余用等高占位块撑住滚动高度,因此滚动条长度、
 * 滚动到底、跳转到指定消息全部仍然正确。
 *
 * 阈值取 8(原为 12):实测 12 条全量挂载 87.5ms / 1725 DOM,而 13 条起走虚拟滚动
 * 只要 14.4ms / 315 DOM —— 断崖正好卡在第 12/13 条之间,而常见对话规模恰好落在
 * 这段「不虚拟化」的区间里。降到 8 后 9 条以上就开始卸载视口外的气泡。
 * 不能取更小(如 4):气泡太少时估算高度带来的滚动条抖动比省下的渲染更明显。 */
const THRESHOLD = 8;
const OVERSCAN = 900;
/** 没有实测高度时的兜底估算参数(见 estimateH) */
const EST_CHARS_PER_LINE = 40; // 气泡最宽 90%、13px 中文约 40 字/行(保守估算)
const EST_LINE_H = 22; // 行高(leading-relaxed × 13px ≈ 21px)
const EST_BASE = 64; // 卡片头部/内边距/底部按钮等固定开销
const EST_MIN = 72;
const EST_MAX = 6000;
/** 消息之间的间距 px(启动时从模板的实际 row-gap 读取,参与高度模型) */
const gapPx = ref(16);

/** 尾部锚定:渲染窗口从末尾往前推(跟随到底/刚打开对话时)。
 *  打开对话时大部分消息还没实测高度,「底部在哪」= totalH - clientHeight 依赖估算,
 *  天然不准,只能靠多帧收敛去追;锚定尾部后窗口与底部位置解耦,首帧直接就是最终形态。 */
const tailAnchored = ref(true);

/** 实测高度(msgId → px);未测到的消息按正文量估算(见 estimateH)。
 *  用普通 Map + Fenwick 树维护前缀和:流式时高度每帧只变末尾一条,
 *  增删改与查询都是 O(log n),不再每帧重建 O(n) 的 itemH/offsets 数组。 */
const heights = new Map<string, number>();
let orderIds: string[] = [];
let idPos = new Map<string, number>();
let bit: number[] = [];
let bitN = 0;
const layoutVer = ref(0);
const viewTop = ref(0);
const viewH = ref(0);
const virtual = computed(() => props.messages.length > THRESHOLD);

/** 需要播放入场动画的消息 id(只有「刚到达」的消息)。
 *  只标记最近一批新增,动画播完就移除:虚拟滚动向上翻页回填历史时重新挂载的
 *  消息不带动画,避免「新加载的气泡闪一下」。 */
const enterIds = reactive(new Set<string>());

/** 一条消息的正文量(字符):优先段模型(流式/新数据),其次旧的 text/think 字段 */
function contentChars(m: ChatMessage): number {
  const segs = m.view ?? m.segments;
  if (segs && segs.length) {
    let n = 0;
    for (const s of segs) {
      /* 工具段没有正文,按一行工具条的量估算 */
      n += s.type === 'tool' ? EST_CHARS_PER_LINE : (s.text ?? '').length;
    }
    return n;
  }
  return (m.text ?? '').length || (m.think ?? '').length;
}

/** 未实测消息的高度估算:按正文量粗估,比统一给一个常数更接近真实高度。
 *  只影响「还没进过视口」的消息撑起的滚动高度,进入视口后立刻被实测值取代;
 *  估得准的好处是滚动条长度、缩略位置更稳定,不会被虚高虚低反复调整。 */
function estimateH(m: ChatMessage): number {
  const chars = contentChars(m);
  if (chars <= 0) return EST_BASE + EST_MIN / 2;
  const lines = Math.ceil(chars / EST_CHARS_PER_LINE);
  return Math.min(EST_MAX, Math.max(EST_MIN, EST_BASE + lines * EST_LINE_H));
}

/* ---------- 高度布局:Fenwick 树维护前缀和 ---------- */

function itemBaseH(i: number): number {
  const m = props.messages[i];
  if (!m) return gapPx.value;
  return (heights.get(m.id) ?? estimateH(m)) + gapPx.value;
}

function bitBuild() {
  const msgs = props.messages;
  const n = msgs.length;
  orderIds = msgs.map((m) => m.id);
  idPos = new Map(orderIds.map((id, i) => [id, i]));
  bit = new Array<number>(n + 1).fill(0);
  for (let i = 1; i <= n; i++) {
    bit[i] += itemBaseH(i - 1);
    const p = i + (i & -i);
    if (p <= n) bit[p] += bit[i];
  }
  bitN = n;
}

function rebuildLayout() {
  bitBuild();
  layoutVer.value++;
}

// 消息条数/首尾 id 变化(追加、删除、切对话/恢复历史)时重建前缀树
watch(
  [() => props.messages.length, () => props.messages[0]?.id ?? '', () => props.messages[props.messages.length - 1]?.id ?? ''],
  () => rebuildLayout(),
  { immediate: true }
);

function ensureLayout() {
  const n = props.messages.length;
  if (bitN !== n) {
    bitBuild();
    return;
  }
  if (n > 0 && (orderIds[0] !== props.messages[0].id || orderIds[n - 1] !== props.messages[n - 1].id)) {
    bitBuild();
  }
}

function bitAdd(i0: number, delta: number) {
  for (let i = i0 + 1; i <= bitN; i += i & -i) bit[i] += delta;
}

/** 前 count 条消息的总高度(prefix(count) 即第 count 条消息的顶部偏移) */
function prefix(count: number): number {
  let s = 0;
  for (let i = Math.min(Math.max(count, 0), bitN); i > 0; i -= i & -i) s += bit[i];
  return s;
}

function offsetAt(i: number): number {
  return prefix(i);
}

/** 最大的 idx(count 语义,0..bitN)使 prefix(idx) <= target */
function bitLargestLE(target: number): number {
  let idx = 0;
  let rem = target;
  let step = 1;
  while (step << 1 <= bitN) step <<= 1;
  for (; step > 0; step >>= 1) {
    const next = idx + step;
    if (next <= bitN && bit[next] <= rem) {
      idx = next;
      rem -= bit[next];
    }
  }
  return idx;
}

/** 内容总高度 */
const totalH = computed(() => {
  layoutVer.value;
  ensureLayout();
  return prefix(bitN);
});
/** 当前渲染窗口 [start, end) */
const range = computed(() => {
  const n = props.messages.length;
  layoutVer.value;
  gapPx.value;
  tailAnchored.value;
  viewTop.value;
  viewH.value;
  if (!virtual.value || n === 0) return { start: 0, end: n };
  ensureLayout();
  /* 尾部锚定:按前缀和找到「末尾往前凑够一屏 + OVERSCAN」的起点(等价旧版从后累加) */
  if (tailAnchored.value) {
    const need = Math.max(viewH.value, 0) + OVERSCAN;
    let start = bitLargestLE(prefix(n) - need);
    if (start > n - 1) start = n - 1;
    return { start, end: n };
  }
  const top = viewTop.value - OVERSCAN;
  const bottom = viewTop.value + viewH.value + OVERSCAN;
  let start = bitLargestLE(top - 0.001);
  if (start > n - 1) start = n - 1;
  /* bitLargestLE(bottom) 返回的是「起始偏移 < bottom 的最后一条」本身,
   * 而 end 是开区间上界,必须 +1 把这条也渲染进去:
   * 它正是跨过下边界的那条 —— 低于 OVERSCAN(900px)的消息被漏掉看不出问题,
   * 但长回复 / 展开的详情一条就有一两千 px,它的顶部落在视口底部附近、整条又被排除,
   * 表现就是视口下半截一大片空白,还要再往下滚过它一条的高度它才被挂载出来。 */
  let end = bitLargestLE(bottom - 0.001) + 1;
  if (end < start) end = start;
  if (end > n) end = n;
  return { start, end };
});
const rendered = computed(() => props.messages.slice(range.value.start, range.value.end));
/** 上方占位(减去一个间距:占位块自身也会分到一个间距) */
const padTop = computed(() => {
  if (!virtual.value) return 0;
  const st = range.value.start;
  return Math.max(0, (st >= props.messages.length ? 0 : offsetAt(st)) - gapPx.value);
});
/** 下方占位 */
const padBottom = computed(() => {
  if (!virtual.value) return 0;
  const end = range.value.end;
  const total = totalH.value;
  return Math.max(0, total - (end >= props.messages.length ? total : offsetAt(end)));
});

/** 当前阅读位置的消息下标(右侧位置指示器据此画「已读/当前」刻度,抽屉据此高亮)。
 *
 *  口径:视口在整段内容里的**相对位置**——贴顶 = 第一条,贴底 = 最后一条。
 *
 *  为什么不用「视口顶部往下 1/3 屏落在哪条消息里」:那条探针只在视口上部一小段里移动,
 *  视口下半屏的内容永远够不到它。消息较少或窗口较大时(内容刚够一屏、甚至不足一屏),
 *  整段对话里探针几乎不动,指示器于是永远停在第 2 根刻度上、滚到底也不动(用户实测:
 *  「不管怎么滚,只有前面两个横杆在动」)。相对位置还跟「刻度等距排布」的视觉编码一致:
 *  滚动多少,指针就走多少,不会「滚了一大段、指针没走几格」。 */
const activeIndex = computed(() => {
  const n = props.messages.length;
  if (n === 0) return -1;
  layoutVer.value;
  ensureLayout();
  const total = totalH.value;
  const maxScroll = total - viewH.value;
  /* 内容不足一屏(含恰好一屏):没有可滚动的范围,整段都在视野里 → 位置就是最后一条 */
  if (maxScroll <= 0.5) return n - 1;
  /* 探针 = 按滚动比例折算回内容轴上的位置(0 → 内容顶部,1 → 内容底部) */
  const probe = Math.min(total, Math.max(0, (viewTop.value / maxScroll) * total));
  /* 二分找「顶部 ≤ probe 的最后一条」:滚动时每条消息都算一次,长对话里别做线性扫描 */
  let lo = 0;
  let hi = n - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (prefix(mid) <= probe) lo = mid;
    else hi = mid - 1;
  }
  return lo;
});
watch(activeIndex, (i) => emit('progress', i), { immediate: true });

/** 同步视口位置/尺寸(scroll 与 resize 时调用) */
const syncViewport = () => {
  const el = containerRef.value;
  if (!el) return;
  viewTop.value = el.scrollTop;
  viewH.value = el.clientHeight;
};

/** 消息 id 的内容顶部偏移 */
const offsetOf = (id: string): number => {
  const i = idPos.get(id) ?? props.messages.findIndex((m) => m.id === id);
  return i < 0 ? 0 : offsetAt(i);
};

/** 测量已渲染消息的真实高度(估算 → 实测),并校正滚动位置避免跳动 */
const measure = () => {
  const el = containerRef.value;
  if (!el || !virtual.value) return;
  const nodes = el.querySelectorAll<HTMLElement>('[data-mid]');
  if (nodes.length === 0) return;
  const anchorId = nodes[0].dataset.mid || '';
  ensureLayout();
  const before = offsetOf(anchorId);
  let changed = false;
  /* 先读完所有节点的 offsetHeight(避免边写边读的布局抖动),再统一更新 Fenwick */
  const updates: { idx: number; delta: number }[] = [];
  nodes.forEach((nd) => {
    const id = nd.dataset.mid;
    if (!id) return;
    const h = nd.offsetHeight;
    if (h > 0 && Math.abs((heights.get(id) ?? -1) - h) > 1) {
      const idx = idPos.get(id);
      const m = idx === undefined ? undefined : props.messages[idx];
      if (idx === undefined || !m) return;
      const oldH = heights.get(id) ?? estimateH(m);
      updates.push({ idx, delta: h - oldH });
      heights.set(id, h);
      changed = true;
    }
  });
  if (!changed) return;
  for (const u of updates) bitAdd(u.idx, u.delta);
  layoutVer.value++; // 一次批量更新,只触发一次下游重算(O(log n) 即可重算范围/占位)
  const after = offsetOf(anchorId);
  /* 锁定滚动位置期间不做校正(展开/收起详情导致的高度变化不该移动视口) */
  if (holdTop === null && !follow && !settling && after !== before) el.scrollTop += after - before;
};
let measureRaf = 0;
const scheduleMeasure = () => {
  if (measureRaf) return;
  measureRaf = requestAnimationFrame(() => {
    measureRaf = 0;
    measure();
  });
};

/* ---------- 收敛式滚动 ----------
 * 长对话里大部分消息只有估算高度,一次性 scrollTop = scrollHeight 会落在「虚高」
 * 位置,等它们进入视口拿到真实高度后又离底——表现就是「点一次只滚动一点点」。
 * 这里连续多帧「设置目标位置 → 读 scrollHeight」,直到布局稳定才停。 */
/** 滚动循环的接管令牌:每次开始新的收敛/平滑循环就 +1,先前的循环下一帧自行退出
 *  (两个循环同时写 scrollTop 会互相拉扯,表现就是视口在两地之间来回收缩) */
let scrollSeq = 0;
function settleScroll(compute: (el: HTMLDivElement) => number, maxFrames = 40) {
  const el = containerRef.value;
  if (!el) return;
  const token = ++scrollSeq;
  // 接管进行中的平滑跳转:必须同时取消它的 rAF 并清掉 smoothActive,
  // 否则旧回调在下一帧发现 token 变了直接 return,smoothActive 会永久卡在 true
  smoothActive = false;
  if (smoothRaf) {
    cancelAnimationFrame(smoothRaf);
    smoothRaf = 0;
  }
  let frames = 0;
  let lastKey = Number.NaN;
  let stable = 0;
  /* 上一帧我们自己设置到的位置:用来识别「用户反向拖动」(视口比我们设置的更靠上) */
  let applied = -1;
  settling = true;
  const step = () => {
    if (token !== scrollSeq) return; // 已被新的滚动循环接管
    /* 收敛滚动每帧都会把视口重新设到目标位置:用户此刻若正拖着滚动条往上翻,
     * 会被反复拉回底部(表现就是「怎么拖都翻不上去」)。检测到反向位移就中止收敛。 */
    if (applied >= 0 && el.scrollTop < applied - 4) {
      settling = false;
      follow = false;
      return;
    }
    el.scrollTop = compute(el);
    applied = el.scrollTop;
    syncViewport();
    measure();
    const key = el.scrollHeight + el.scrollTop;
    if (Math.abs(key - lastKey) < 1) {
      if (++stable >= 2) {
        settling = false;
        return;
      }
    } else {
      stable = 0;
      lastKey = key;
    }
    if (++frames < maxFrames) requestAnimationFrame(step);
    else settling = false;
  };
  step();
}

/** 强制打开跟随并滚动到底(收敛式,长对话也一步到位) */
const scrollToBottom = () => {
  follow = true;
  atBottom.value = true;
  tailAnchored.value = true;
  settleScroll((el) => el.scrollHeight);
};

/* ---------- 平滑跳转(只给用户显式触发的跳转用) ----------
 * 不要给滚动容器加 CSS `scroll-behavior: smooth`:本组件所有自动滚动都是「每帧直接写
 * scrollTop」的收敛式循环(流式跟随、高度补测后的位置校正、展开详情锁位、settleScroll),
 * 一旦全局平滑,每次赋值都会变成一段新动画 —— 循环下一帧读回的 scrollTop 只是动画中间值,
 * 「高度 + 位置」的收敛判定立刻失真(表现:滚不到底、视口自己来回飘)。
 * 也不用 scrollTo({behavior:'smooth'}):目标是每帧重读的(虚拟滚动下窗口平移会补测高度,
 * 目标位置本身在动),而原生平滑只认调用那一刻算出的那一个目标。
 * 平滑只用在两处显式跳转:点「滚动到底部」按钮、位置指示器 / 抽屉 / 搜索跳到某条消息。 */
let smoothRaf = 0;
let smoothActive = false;

/** 缓动跑完后还剩的收尾帧上限(60fps 下约 1.5s):目标漂移不收敛时别无限循环 */
const SMOOTH_MAX_FRAMES = 90;

/** 平滑滚动到 compute 每帧给出的目标位置:先按初始距离折算时长做 ease-out,
 *  缓动跑完并不等于到位(这段期间窗口平移会补测高度、目标还会挪),继续按同一目标
 *  收敛到「连续两帧高度与位置都不变」为止。期间按程序化滚动处理(settling):
 *  不跟随、不做位置校正;用户反向拖动立即中止,把控制权交还用户。 */
function smoothScrollTo(compute: (el: HTMLDivElement) => number) {
  const el = containerRef.value;
  if (!el) return;
  // 先取消上一段平滑动画(其回调看到 token 变了会直接返回,不能由它清状态)
  if (smoothRaf) {
    cancelAnimationFrame(smoothRaf);
    smoothRaf = 0;
  }
  const token = ++scrollSeq;
  const from = el.scrollTop;
  const t0 = performance.now();
  const dur = Math.min(460, Math.max(180, Math.abs(Math.max(0, compute(el)) - from) * 0.3));
  let last = from;
  /* 上一帧的内容总高度:用来区分「视口变靠上」是用户拖的,还是高度重算把 scrollTop 夹了 */
  let lastH = el.scrollHeight;
  let key = Number.NaN;
  let stable = 0;
  let frames = 0;
  settling = true;
  smoothActive = true;
  const finish = (box: HTMLDivElement) => {
    smoothRaf = 0;
    smoothActive = false;
    settling = false;
    /* 动画期间 handleScroll 不翻转「是否在底部」(见那里的说明),这里按落点补一次;
     * 落在底部附近就把跟随打开(跳到最新那条之后,流式内容还得继续跟着走) */
    const nearBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 60;
    atBottom.value = nearBottom;
    if (nearBottom) follow = true;
  };
  const step = (now: number) => {
    smoothRaf = 0;
    if (token !== scrollSeq) return; // 已被新的滚动循环接管(新循环已负责清理状态)
    const box = containerRef.value;
    if (!box) {
      smoothActive = false;
      settling = false;
      return;
    }
    /* 用户反向拖动(视口比上一帧我们设置的位置更靠上)→ 中止,别把视口拽回来。
     * 但内容总高度变了的那些帧不算:虚拟滚动会把刚进视口的消息从「估算高度」换成实测高度,
     * 总高变了浏览器就会把 scrollTop 夹回去 —— 长对话里跳转时每帧都在发生,那不是用户拖的。
     * (真用户拖滚动条时总高度不变,下一帧照样能认出来。) */
    if (box.scrollTop < last - 4 && box.scrollHeight === lastH) {
      smoothActive = false;
      settling = false;
      follow = false;
      return;
    }
    lastH = box.scrollHeight;
    const to = Math.max(0, compute(box));
    const p = Math.min(1, (now - t0) / dur);
    box.scrollTop = from + (to - from) * (1 - (1 - p) ** 3);
    last = box.scrollTop;
    syncViewport();
    measure();
    if (p >= 1) {
      const k = box.scrollHeight + box.scrollTop;
      if (Math.abs(k - key) < 1) {
        if (++stable >= 2) {
          finish(box);
          return;
        }
      } else {
        stable = 0;
        key = k;
      }
    }
    if (++frames > SMOOTH_MAX_FRAMES) {
      finish(box);
      return;
    }
    smoothRaf = requestAnimationFrame(step);
  };
  smoothRaf = requestAnimationFrame(step);
}

/** 中止进行中的平滑跳转(用户滚轮 / 触摸接管,控制权交还用户) */
function abortSmooth() {
  if (!smoothActive) return;
  if (smoothRaf) cancelAnimationFrame(smoothRaf);
  smoothRaf = 0;
  smoothActive = false;
  scrollSeq++;
  settling = false;
}

/** 「滚动到底部」悬浮按钮:带动画滚到底(打开对话、发送消息那些自动到底仍是瞬时收敛) */
const smoothScrollToBottom = () => {
  follow = true;
  /* 点下去就让按钮消失:动画期间 handleScroll 不更新 atBottom,留着按钮会一直悬在飞行的内容上 */
  atBottom.value = true;
  smoothScrollTo((el) => el.scrollHeight);
};

/** 把指定消息对齐到视口顶部(内容自上而下生长),同样用收敛式滚动多帧校正 */
const alignMsgTop = (msgId: string, pad = 8) => {
  follow = true;
  settleScroll((el) => {
    const node = el.querySelector<HTMLElement>(`#msg-${CSS.escape(msgId)}`);
    /* 虚拟滚动下目标消息可能不在渲染窗口内(例如用户上滑到历史再发送):
     * 此时退回「滚到底部」——最新消息一定在末尾,滚到底即可看到它 */
    if (!node) return el.scrollHeight;
    const top = node.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop;
    return Math.max(0, top - pad);
  });
};

/** 某条消息顶部在滚动内容里的位置(优先实测节点;虚拟滚动下还没挂载时退回高度模型) */
const msgTop = (msgId: string, pad = 8): number => {
  const el = containerRef.value;
  if (!el) return 0;
  const node = el.querySelector<HTMLElement>(`#msg-${CSS.escape(msgId)}`);
  const raw = node
    ? node.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop
    : offsetOf(msgId);
  return Math.max(0, raw - pad);
};

/** 跳转到指定消息(对话导航 / 搜索结果用):不在渲染窗口内时先把窗口挪过去,再平滑滚到它。
 *  目标是每帧重读的(msgTop):跳转途中窗口跟着视口平移,沿途的消息会被挂载并补测高度,
 *  高度模型随之变化,一次算好的目标落不到实处。 */
const scrollToMessage = async (id: string) => {
  const idx = props.messages.findIndex((m) => m.id === id);
  if (idx < 0) return;
  /* 跳到中间不是要「看最新内容」:先关跟随,落点是否跟随交给 handleScroll 按位置判定 */
  follow = false;
  if (virtual.value) {
    /* 跳转目标是中间位置:先解除尾部锚定,再按偏移量把窗口挪过去 */
    tailAnchored.value = false;
    ensureLayout();
    viewTop.value = Math.max(0, offsetAt(idx) - OVERSCAN / 2);
    await nextTick();
  }
  smoothScrollTo(() => msgTop(id));
};
defineExpose({ scrollToMessage });

/* 打开/切换对话:清空高度缓存并直接滚动到底部 */
watch(
  () => props.convId,
  () => {
    heights.clear();
    rebuildLayout();
    enterIds.clear();
    measuredWindowKey = ''; // 新对话的渲染窗口要重新量一次
    /* 切对话先把「尾部锚定」打开:渲染窗口直接从末尾往前推,
     * 首帧就是最终形态。旧做法是先把视口位置归零、再用收敛式滚动逐帧追到底,
     * 而「底部在哪」依赖尚未实测的高度,追的过程就是「先渲染中间消息再纠正」。 */
    tailAnchored.value = true;
    viewTop.value = 0;
    scrollToBottom();
  },
  { flush: 'post' }
);

/* 滚动:只维护「是否在底部」与「回到底部恢复跟随」。
 * 取消跟随交给明确的用户意图(wheel / touchmove / 视口向上位移),避免内容长高引发的被动位移被误判。 */
/** 上一次 scroll 事件时的视口位置(用于识别用户主动向上位移) */
let lastTop = 0;
const handleScroll = () => {
  const el = containerRef.value;
  if (!el) return;
  const prevTop = lastTop;
  lastTop = el.scrollTop;
  syncViewport();
  /* 锁定期内视口若离开了锁定位置,说明是用户自己滚的:立刻解锁,把控制权交还用户 */
  if (holdTop !== null && Math.abs(el.scrollTop - holdTop) > 2) releaseHold();
  const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 60;
  /* 平滑跳转进行中不翻转「是否在底部」:飞到一半时 nearBottom 还是 false,
   * 「滚动到底部」按钮会先闪出来、落到底又消失。落点由 smoothScrollTo 收尾时补一次。 */
  if (!smoothActive) atBottom.value = nearBottom;
  /* 跟随底部时渲染窗口锚定尾部(与「底部在哪」的估算误差解耦);
   * 离开底部改用「视口顶部偏移」坐标系,按用户实际位置计算窗口 */
  tailAnchored.value = nearBottom;
  if (settling) return; // 程序化滚动期间不动跟随状态
  /* 视口向上位移 = 用户要往上翻页(拖滚动条、滚轮、PageUp 都算)。
   * 旧实现只在「还有消息在流式」时才据此取消跟随,于是回复结束后的普通对话里
   * 往上拖会被一直判定为「仍在跟随」,随后任何内容尺寸变化(高度补测、图片载入、
   * 渲染窗口回填)都会把视口吸回底部,表现为「一往上翻就被弹回去」。 */
  if (el.scrollTop < prevTop - 1) {
    follow = false;
    return;
  }
  if (nearBottom) follow = true;
};

/* 滚轮上滑 = 明确的用户意图,立即取消跟随 */
const onWheel = (e: WheelEvent) => {
  releaseHold();
  if (e.deltaY < 0) {
    follow = false;
    abortSmooth();
  }
};
const onTouchMove = () => {
  releaseHold();
  follow = false;
  abortSmooth();
};

/** 解除滚动位置锁定,并恢复浏览器的滚动锚定 */
function releaseHold() {
  holdTop = null;
  const el = containerRef.value;
  if (el) el.style.overflowAnchor = '';
}

/** 用户主动展开/收起某轮详情(RoundBlock 派发的 felix-detail-toggle):
 * 取消跟随底部并锁住当前滚动位置,让详情「从工具条下方往下展开」而不是把视口挪到别处。 */
const onDetailToggle = () => {
  const el = containerRef.value;
  if (!el) return;
  follow = false;
  holdTop = el.scrollTop;
  holdH = el.scrollHeight;
  holdStable = 0;
  holdFrames = 0;
  /* 渲染窗口改为「按视口位置」计算(取消尾部锚定)后再锁视口:
   * 尾部锚定下窗口是从末尾往前「凑够一屏 + OVERSCAN」推出来的,详情展开让某条消息一次性
   * 长高几千 px 时,一次就能凑够 → 窗口起点(以及它上方的 padTop 占位高度)立刻后移,
   * 而视口被 hold 锁住不动 → 表现就是「点开详情,气泡上方凭空多出一大段空白」。
   * 按视口位置算窗口只与 viewTop 有关,与消息高度变化解耦,展开期间窗口不再移动。 */
  tailAnchored.value = false;
  viewTop.value = el.scrollTop;
  viewH.value = el.clientHeight;
  /* 必须临时关掉浏览器滚动锚定:详情一次插入上千 px 时,浏览器为了让视口里的锚点元素
   * 保持不动,会把 scrollTop 往下推同样距离(实测 2000px 详情 → 视口下移 1644px),
   * 表现就是「点开详情后视口跳到中间」。RO 回调里把视口按回原位挡不住它(锚定调整
   * 发生在测量之后),只能在这段时间里整个关掉锚定。布局稳定后由 releaseHold 恢复。 */
  el.style.overflowAnchor = 'none';
};

/* ResizeObserver:内容尺寸变化时在同一帧内跟随到底(消除自动滚动延迟)+ 补测高度 */
let ro: ResizeObserver | null = null;
onMounted(() => {
  nextTick(() => {
    /* 实测消息间距(参与高度模型,避免硬编码与主题字号不一致) */
    const inner = innerRef.value;
    if (inner) {
      const g = parseFloat(getComputedStyle(inner).rowGap || '0');
      if (g > 0) gapPx.value = g;
    }
    syncViewport();
    scrollToBottom();
  });
  ro = new ResizeObserver(() => {
    const el = containerRef.value;
    if (!el) return;
    syncViewport();
    measure();
    /* 展开/收起详情期间:把视口按回锁定位置,既不跟随底部、也不做高度校正。
     * 布局稳定(连续几帧内容高度不变)或超过上限帧数后自动解锁。 */
    if (holdTop !== null) {
      el.scrollTop = holdTop;
      syncViewport();
      const h = el.scrollHeight;
      if (h === holdH) {
        if (++holdStable >= 3) releaseHold();
      } else {
        holdH = h;
        holdStable = 0;
      }
      if (++holdFrames > HOLD_MAX_FRAMES) releaseHold();
      return;
    }
    if (!follow || settling) return;
    el.scrollTop = el.scrollHeight;
    atBottom.value = true;
  });
  if (innerRef.value) ro.observe(innerRef.value);
  if (containerRef.value) ro.observe(containerRef.value);
});
onBeforeUnmount(() => {
  ro?.disconnect();
  ro = null;
  if (measureRaf) cancelAnimationFrame(measureRaf);
  abortSmooth();
});

/* 渲染窗口变化后补测高度(窗口平移不改变总高度,ResizeObserver 不会触发);
 * 单条消息高度变化由 ResizeObserver 覆盖,不必跟着消息数据每帧测量。
 *
 * watch 源必须用标量(start/end/virtual):range 每次求值都会返回新对象,
 * 直接 watch(range) 时流式每帧 patch 都会换上新的 props.messages 数组 →
 * range 重算出新对象 → 即使窗口没变也触发一次遍历 + 读 N 个 offsetHeight,
 * 与「不必跟着消息数据每帧测量」的实现意图矛盾。
 * 另外窗口内消息 id 集合没变时也不测(高度变化已由 ResizeObserver 覆盖)。 */
let measuredWindowKey = '';
watch(
  [() => range.value.start, () => range.value.end, virtual],
  () => {
    if (!virtual.value) {
      measuredWindowKey = '';
      return;
    }
    const key = rendered.value.map((m) => m.id).join('|');
    if (key === measuredWindowKey) return;
    measuredWindowKey = key;
    nextTick(scheduleMeasure);
  },
  { flush: 'post' }
);

/* 入场动画标记:默认 pre flush(早于 DOM 更新),新增消息首次挂载就带动画;
 * 动画播完清掉标记,此后重新挂载(虚拟滚动回填历史)不再重播。 */
watch(
  () => props.messages.length,
  (len, oldLen) => {
    const added = len > (oldLen ?? 0) ? props.messages.slice(oldLen ?? 0) : [];
    /* 打开/切换对话(整体注入)不播动画:只有「少量新增到达」才算新气泡 */
    if (added.length === 0 || added.length > 3) return;
    const ids = added.map((m) => m.id);
    for (const id of ids) enterIds.add(id);
    window.setTimeout(() => {
      for (const id of ids) enterIds.delete(id);
    }, 400);
  }
);

/* 消息数组变长有两种来源,必须分开处理:
 *  1) 用户发送(user 消息 + AI 占位同批加入)→ 由 alignTarget 显式信号负责对齐顶部;
 *  2) 历史对话后台异步加载(整个对话一次性注入)→ 直接滚到底,看最新内容。
 * 旧实现用「变长且含 user 消息」区分,对来源 2 同样成立,于是打开未加载完的历史对话
 * 会被对齐到第 2 条消息(第一条 AI 回复),表现就是「打开没到底」。 */
watch(
  () => props.messages,
  (msgs, old) => {
    const oldLen = old ? old.length : 0;
    if (msgs.length <= oldLen) return;
    /* 本次新增里包含待对齐的 AI 消息 → 交给下面的 alignTarget watch 处理 */
    const alignId = props.alignTarget?.id;
    const added = msgs.slice(oldLen);
    if (alignId && added.some((m) => m.id === alignId)) return;
    scrollToBottom();
  },
  { flush: 'post' }
);

/* 用户发送消息:把紧随其后的 AI 气泡对齐到视口顶部,回复自上而下生长;
 * 内容长到超出视口后由 ResizeObserver 跟随到底部。
 * 只认父组件的显式信号,不做任何启发式推断。 */
watch(
  () => props.alignTarget?.seq,
  (seq) => {
    if (seq === undefined) return;
    const id = props.alignTarget?.id;
    if (!id) return;
    /* 等本轮 patch 完成、节点挂载后再测量(虚拟滚动窗口也已在 post 阶段更新) */
    nextTick(() => alignMsgTop(id));
  },
  { flush: 'post' }
);
</script>

<template>
  <div class="relative flex-1 min-w-0 min-h-0 flex flex-col">
    <!-- 右侧 pr-[54px] = 22px 正文留白 + 32px 位置指示器列宽:指示器是绝对定位浮层
         (见 ChatNavRail.vue / .nav-rail),不占布局,正文右侧的让位要在这里补,滚动条才留在最右缘 -->
    <div
      class="flex-1 overflow-y-auto overflow-x-hidden pl-[20px] pr-[54px] pt-[18px] pb-2.5 scroll"
      ref="containerRef"
      @scroll.passive="handleScroll"
      @wheel.passive="onWheel"
      @touchmove.passive="onTouchMove"
      @felix-detail-toggle="onDetailToggle"
    >
      <div ref="innerRef" class="min-h-full min-w-0 w-full flex flex-col gap-4">
        <!-- 虚拟滚动上方占位(未渲染消息按已测高度/平均高度撑起) -->
        <div v-if="padTop > 0" :style="{ height: padTop + 'px' }" aria-hidden="true"></div>
        <MessageItem
          v-for="m in rendered"
          :key="m.id"
          :conv-id="convId"
          :msg="m"
          :activity="m === lastMessage ? activity : null"
          :can-resume="m.id === resumeMsgId"
          :enter-anim="enterIds.has(m.id)"
          :stream-rate="streamRate"
          :tok-rate="tokRate"
          :live-tok-rate="liveTokRate"
          :on-save-attachment="onSaveAttachment"
        :on-reveal-attachment="onRevealAttachment"
          :on-read-attachment="onReadAttachment"
          :on-read-inline-html="onReadInlineHtml"
          :on-save-folder="onSaveFolder"
          :on-regenerate="onRegenerate"
          :on-revert-here="onRevertHere"
          :on-fork="onFork"
          :on-start-edit="onStartEdit"
          :on-delete-msg="onDeleteMsg"
          :on-reanswer="onReanswer"
          :on-continue="onContinue"
          :on-open-path="onOpenPath"
        />
        <!-- 虚拟滚动下方占位 -->
        <div v-if="padBottom > 0" :style="{ height: padBottom + 'px' }" aria-hidden="true"></div>
      </div>
    </div>
    <FelixActivityDock
      v-if="lastMessage && !atBottom"
      :activity="activity"
      @jump="smoothScrollToBottom"
    />
  </div>
</template>
