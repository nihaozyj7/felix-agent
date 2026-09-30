<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount, useSlots } from 'vue';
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
 * 自动跟随不再依赖 watch(messages)(布局变化发生在一帧之后,表现就是「有延迟」),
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

/* ---------- 收敛式滚动 ----------
 * 列表项用 content-visibility 估算未渲染项的高度,一次性 scrollTop = scrollHeight 会落在
 * 「虚高」位置(未渲染项按估高计算),等它们进入视口展开、真实高度变大后又离底——
 * 表现就是「点一次只滚动一点点」。
 * 这里连续多帧「设置目标位置 → 读 scrollHeight」,直到布局稳定才停,保证真正到底。 */
function settleScroll(compute: (el: HTMLDivElement) => number, maxFrames = 40) {
  const el = containerRef.value;
  if (!el) return;
  let frames = 0;
  let lastKey = Number.NaN;
  let stable = 0;
  settling = true;
  const step = () => {
    el.scrollTop = compute(el);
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

/** 把指定消息对齐到视口顶部(内容自上而下生长),同样用收敛式滚动多帧校正:
 * 上方未渲染消息按估算高度参与布局,一次定位会偏移,多帧校正后才是准确位置。 */
const alignMsgTop = (msgId: string, pad = 8) => {
  follow = true;
  settleScroll((el) => {
    const node = el.querySelector<HTMLElement>(`#msg-${CSS.escape(msgId)}`);
    if (!node) return el.scrollTop;
    const top = node.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop;
    return Math.max(0, top - pad);
  });
};

/* 打开/切换对话:直接滚动到底部 */
watch(() => props.convId, () => scrollToBottom(), { flush: 'post' });

/* 滚动:只维护「是否在底部」与「回到底部恢复跟随」。
 * 取消跟随交给明确的用户意图(wheel / touchmove),避免内容长高引发的被动位移被误判。 */
const handleScroll = () => {
  const el = containerRef.value;
  if (!el) return;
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

/* ResizeObserver:内容尺寸变化时在同一帧内跟随到底(消除自动滚动延迟) */
let ro: ResizeObserver | null = null;
onMounted(() => {
  scrollToBottom();
  ro = new ResizeObserver(() => {
    const el = containerRef.value;
    if (!el || !follow || settling) return;
    el.scrollTop = el.scrollHeight;
    atBottom.value = true;
  });
  if (innerRef.value) ro.observe(innerRef.value);
  if (containerRef.value) ro.observe(containerRef.value);
});
onBeforeUnmount(() => {
  ro?.disconnect();
  ro = null;
});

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
        <MessageItem
          v-for="m in messages"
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
