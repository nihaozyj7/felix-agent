<script setup lang="ts">
import { ref, computed, watch, reactive, nextTick, onMounted, onBeforeUnmount, useSlots } from 'vue';
import type { ChatMessage } from '../types';
import { ArrowDownIcon, LogoIcon } from './icons';
import MessageItem from './MessageItem.vue';

const props = defineProps<{
  convId: string;
  messages: ChatMessage[];
  /** 当前是否有流式回复在接收(自动滚动跟随仅流式期间生效) */
  streaming: boolean;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0 = 不显示) */
  tokRate: number;
  onSaveAttachment: (path: string) => void;
  onReadAttachment: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  onEditMsg: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  onOpenPath: (path: string) => void;
}>();

const slots = useSlots();

const containerRef = ref<HTMLDivElement | null>(null);
const innerRef = ref<HTMLDivElement | null>(null);

/* ---------- 滚动跟随 ----------
 * 自动跟随不依赖 watch(messages)(布局变化发生在一帧之后,表现就是「有延迟」),
 * 改用 ResizeObserver 直接监听内容区尺寸:内容一长高就在同一帧滚到底。
 *  - 用户主动上滑(wheel up / touchmove / 拖滚动条)→ 取消跟随
 *  - 滚回底部附近 → 恢复跟随
 *  - 发送新消息 / 切换对话 → 强制打开跟随并滚到底 */
let follow = false;
/* 收敛式滚动进行中:期间不改动跟随状态(程序化滚动产生的 scroll 事件不代表用户意图) */
let settling = false;

/* 是否位于底部:用于显示「滚动到底部」悬浮按钮 */
const atBottom = ref(true);

/* 是否仍有消息在流式接收或播放 */
const anyLive = computed(() => props.streaming || props.messages.some((m) => m.streaming));

/* ---------- 虚拟滚动(气泡多时不卡顿) ----------
 * 卡顿主因是 DOM 规模(每条消息都要跑 markdown/行内解析并挂载几十个节点),
 * OVERSCAN 像素内的消息,其余用等高占位块撑住滚动高度,因此滚动条长度、
 * 滚动到底、跳转到指定消息全部仍然正确。阈值取 12:打开对话只挂载最近几条,
 * 打开大对话不再一次性挂载全部历史消息。 */
const THRESHOLD = 12;
const OVERSCAN = 900;
const DEFAULT_H = 160;
/** 消息之间的间距 px(启动时从模板的实际 row-gap 读取,参与高度模型) */
const gapPx = ref(16);

/** 实测高度(msgId → px);未测到的消息以已测平均高度估算 */
const heights = reactive(new Map<string, number>());
const viewTop = ref(0);
const viewH = ref(0);
const virtual = computed(() => props.messages.length > THRESHOLD);

/** 每条消息占位高度(含间距) */
const itemH = computed(() => {
  let sum = 0;
  let cnt = 0;
  for (const h of heights.values()) {
    sum += h;
    cnt++;
  }
  const avg = cnt > 0 ? sum / cnt : DEFAULT_H;
  return props.messages.map((m) => (heights.get(m.id) ?? avg) + gapPx.value);
});
/** 前缀偏移(offsets[i] = 第 i 条消息顶部相对内容顶部的距离) */
const offsets = computed(() => {
  const hs = itemH.value;
  const o = new Array<number>(hs.length);
  let acc = 0;
  for (let i = 0; i < hs.length; i++) {
    o[i] = acc;
    acc += hs[i];
  }
  return o;
});
/** 内容总高度 */
const totalH = computed(() => {
  const o = offsets.value;
  const hs = itemH.value;
  return o.length ? o[o.length - 1] + hs[hs.length - 1] : 0;
});
/** 当前渲染窗口 [start, end) */
const range = computed(() => {
  const n = props.messages.length;
  if (!virtual.value || n === 0) return { start: 0, end: n };
  const off = offsets.value;
  const top = viewTop.value - OVERSCAN;
  const bottom = viewTop.value + viewH.value + OVERSCAN;
  let start = 0;
  while (start < n - 1 && off[start + 1] < top) start++;
  let end = start;
  while (end < n && off[end] < bottom) end++;
  return { start, end };
});
const rendered = computed(() => props.messages.slice(range.value.start, range.value.end));
/** 上方占位(减去一个间距:占位块自身也会分到一个间距) */
const padTop = computed(() =>
  virtual.value ? Math.max(0, (offsets.value[range.value.start] ?? 0) - gapPx.value) : 0
);
/** 下方占位 */
const padBottom = computed(() =>
  virtual.value ? Math.max(0, totalH.value - (offsets.value[range.value.end] ?? totalH.value)) : 0
);

/** 同步视口位置/尺寸(scroll 与 resize 时调用) */
const syncViewport = () => {
  const el = containerRef.value;
  if (!el) return;
  viewTop.value = el.scrollTop;
  viewH.value = el.clientHeight;
};

/** 消息 id 的内容顶部偏移 */
const offsetOf = (id: string): number => {
  const i = props.messages.findIndex((m) => m.id === id);
  return i < 0 ? 0 : offsets.value[i] ?? 0;
};

/** 测量已渲染消息的真实高度(估算 → 实测),并校正滚动位置避免跳动 */
const measure = () => {
  const el = containerRef.value;
  if (!el || !virtual.value) return;
  const nodes = el.querySelectorAll<HTMLElement>('[data-mid]');
  if (nodes.length === 0) return;
  const anchorId = nodes[0].dataset.mid || '';
  const before = offsetOf(anchorId);
  let changed = false;
  nodes.forEach((nd) => {
    const id = nd.dataset.mid;
    if (!id) return;
    const h = nd.offsetHeight;
    if (h > 0 && Math.abs((heights.get(id) ?? -1) - h) > 1) {
      heights.set(id, h);
      changed = true;
    }
  });
  if (!changed) return;
  const after = offsetOf(anchorId);
  if (!follow && !settling && after !== before) el.scrollTop += after - before;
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
function settleScroll(compute: (el: HTMLDivElement) => number, maxFrames = 40) {
  const el = containerRef.value;
  if (!el) return;
  let frames = 0;
  let lastKey = Number.NaN;
  let stable = 0;
  settling = true;
  const step = () => {
    el.scrollTop = compute(el);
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
  settleScroll((el) => el.scrollHeight);
};

/** 把指定消息对齐到视口顶部(内容自上而下生长),同样用收敛式滚动多帧校正 */
const alignMsgTop = (msgId: string, pad = 8) => {
  follow = true;
  settleScroll((el) => {
    const node = el.querySelector<HTMLElement>(`#msg-${CSS.escape(msgId)}`);
    if (!node) return el.scrollTop;
    const top = node.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop;
    return Math.max(0, top - pad);
  });
};

/** 跳转到指定消息(对话导航 / 搜索结果用):不在渲染窗口内时先把窗口挪过去 */
const scrollToMessage = async (id: string) => {
  const idx = props.messages.findIndex((m) => m.id === id);
  if (idx < 0) return;
  if (virtual.value) {
    viewTop.value = Math.max(0, (offsets.value[idx] ?? 0) - OVERSCAN / 2);
    await nextTick();
  }
  alignMsgTop(id);
};
defineExpose({ scrollToMessage });

/* 打开/切换对话:清空高度缓存并直接滚动到底部 */
watch(
  () => props.convId,
  () => {
    heights.clear();
    /* 切对话先把视口位置归零再收敛式滚到底:否则会用上一个对话的 scrollTop(可能很大)
     * 算出错误的渲染窗口,先渲染一批中间消息再被纠正,看起来就是「打开慢/闪一下」 */
    viewTop.value = 0;
    scrollToBottom();
  },
  { flush: 'post' }
);

/* 滚动:只维护「是否在底部」与「回到底部恢复跟随」。
 * 取消跟随交给明确的用户意图(wheel / touchmove),避免内容长高引发的被动位移被误判。 */
const handleScroll = () => {
  const el = containerRef.value;
  if (!el) return;
  syncViewport();
  const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 60;
  atBottom.value = nearBottom;
  if (settling) return; // 程序化滚动期间不动跟随状态
  if (nearBottom) follow = true;
  else if (anyLive.value) follow = false;
};

/* 滚轮上滑 = 明确的用户意图,立即取消跟随 */
const onWheel = (e: WheelEvent) => {
  if (e.deltaY < 0) follow = false;
};
const onTouchMove = () => {
  follow = false;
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
});

/* 渲染窗口变化后补测高度(窗口平移不改变总高度,ResizeObserver 不会触发);
 * 单条消息高度变化由 ResizeObserver 覆盖,不必跟着消息数据每帧测量。 */
watch(
  [range, virtual],
  () => {
    if (virtual.value) nextTick(scheduleMeasure);
  },
  { flush: 'post' }
);

/* 用户发送消息(user 消息与 AI 占位同批加入,需检查新增项中是否含 user):
 * 把紧随其后的 AI 气泡对齐到视口顶部,回复自上而下生长;
 * 内容长到超出视口后由 ResizeObserver 跟随到底部。 */
watch(
  () => props.messages,
  (msgs, old) => {
    const oldLen = old ? old.length : 0;
    if (msgs.length <= oldLen) return;
    const added = msgs.slice(oldLen);
    if (!added.some((m) => m.role === 'user')) return;
    const ai = added.find((m) => m.role === 'ai');
    if (ai) alignMsgTop(ai.id);
    else scrollToBottom();
  },
  { flush: 'post' }
);

/* footer(对话结束 diff 卡片)出现时滚到底部,保证用户看得到 */
watch(
  () => !!slots.footer,
  (has) => {
    if (has) scrollToBottom();
  }
);
</script>

<template>
  <div class="relative flex-1 min-h-0 flex flex-col">
    <div
      class="flex-1 overflow-y-auto px-[22px] pt-[18px] pb-2.5 scroll"
      ref="containerRef"
      @scroll.passive="handleScroll"
      @wheel.passive="onWheel"
      @touchmove.passive="onTouchMove"
    >
      <div ref="innerRef" class="min-h-full flex flex-col gap-4">
        <div v-if="messages.length === 0" class="flex-1 flex flex-col items-center justify-center gap-2.5 p-6">
          <div class="w-[52px] h-[52px] rounded-lg bg-weak-card text-text-secondary flex items-center justify-center mb-1">
            <LogoIcon width="24" height="24" />
          </div>
          <div class="text-sm font-semibold tracking-[0.01em] text-text">开始一段新的对话</div>
          <div class="text-[13px] text-text-secondary text-center max-w-[380px] leading-normal">和 Bee 聊聊你的想法与灵感,或粘贴一段文字让它帮你润色。</div>
        </div>
        <!-- 虚拟滚动上方占位(未渲染消息按已测高度/平均高度撑起) -->
        <div v-if="padTop > 0" :style="{ height: padTop + 'px' }" aria-hidden="true"></div>
        <MessageItem
          v-for="m in rendered"
          :key="m.id"
          :conv-id="convId"
          :msg="m"
          :stream-rate="streamRate"
          :tok-rate="tokRate"
          :on-save-attachment="onSaveAttachment"
          :on-read-attachment="onReadAttachment"
          :on-read-inline-html="onReadInlineHtml"
          :on-save-folder="onSaveFolder"
          :on-regenerate="onRegenerate"
          :on-fork="onFork"
          :on-edit-msg="onEditMsg"
          :on-delete-msg="onDeleteMsg"
          :on-reanswer="onReanswer"
          :on-open-path="onOpenPath"
        />
        <!-- 虚拟滚动下方占位 -->
        <div v-if="padBottom > 0" :style="{ height: padBottom + 'px' }" aria-hidden="true"></div>
        <!-- 消息流末尾附加内容(如对话结束自动 diff 卡片) -->
        <slot name="footer" />
      </div>
    </div>
    <button
      v-if="messages.length > 0 && !atBottom"
      class="absolute left-1/2 -translate-x-1/2 bottom-3.5 w-[42px] h-[42px] rounded-full bg-status text-white flex items-center justify-center shadow-[0_4px_14px_rgba(0,0,0,0.35)] z-20 transition-[background-color,scale] hover:bg-[#2b8fd6] hover:scale-[1.06]"
      title="滚动到底部"
      aria-label="滚动到底部"
      @click="scrollToBottom"
    >
      <ArrowDownIcon />
    </button>
  </div>
</template>
