<script setup lang="ts">
import { ref, computed, watch, onMounted, useSlots } from 'vue';
import type { ChatMessage, ToolDisplayMode } from '../types';
import { ArrowDownIcon, LogoIcon } from './icons';
import MessageItem from './MessageItem.vue';

const props = defineProps<{
  convId: string;
  messages: ChatMessage[];
  /** 当前是否有流式回复在接收(自动滚动跟随仅流式期间生效) */
  streaming: boolean;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
  /** 工具调用展示档位(详细卡片 / 紧凑时间线 / 仅摘要) */
  toolDisplay: ToolDisplayMode;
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

/* 滚动跟随:仅在"用户主动滚动"时打断。
 *  - 用户发送消息(新增 user 消息)时强制打开跟随并立即滚到底
 *  - 用户向上滚动(内容高度不变时 scrollTop 减小 = 滚轮向上/拖拽滚动条/键盘)时取消
 *  - 用户向下滚回底部时恢复
 *  - 内容高度变化(打字机文本增长/流式渲染中间状态导致的布局波动)引发的
 *    scrollTop 被动调整,不视为用户滚动,不打断跟随——这是关键:流式渲染中
 *    内容高度会自行波动(如代码块/表格等中间态解析、消息重排),浏览器会把
 *    scrollTop 自动拉回,若按"距底距离"判定会被误判为"用户离开底部",
 *    导致跟随被错误取消、后续输出不再滚动。 */
let follow = false;
let prevLen = 0;
let prevConv = '';
/* 上一次滚动位置与内容高度:用于区分"用户滚动"与"内容高度变化" */
let lastScrollTop = 0;
let lastScrollH = 0;

/* 是否位于底部:用于显示"滚动到底部"悬浮按钮 */
const atBottom = ref(true);

/* 是否仍有消息在流式接收或打字机播放(done 后剩余内容播放期间也跟随滚动) */
const anyLive = computed(() => props.streaming || props.messages.some((m) => m.streaming));

/* 打开/切换对话:直接滚动到底部(长对话也一步到位) */
watch(
  () => props.convId,
  () => {
    if (prevConv === props.convId) return;
    prevConv = props.convId;
    scrollToBottom();
  },
  { flush: 'post' }
);

/* 首次挂载(首帧消息可能为空):一步到位滚到底 */
onMounted(() => {
  prevConv = props.convId;
  scrollToBottom();
});

/* 流式/播放期间持续跟随:内容增长时跟着滚到底。
 * 用 flush:'post'(DOM 更新之后)避免 paint 后的一帧闪烁;
 * 仅流式接收期间生效(平时无新内容,不做跟随,节省性能)。 */
watch(
  [() => props.messages, anyLive],
  () => {
    const el = containerRef.value;
    if (!el || !anyLive.value) return;
    if (follow) {
      el.scrollTop = el.scrollHeight;
      atBottom.value = true;
    }
  },
  { flush: 'post' }
);

/* 新用户消息 → 打开跟随并立即滚到底。
 * 注意:发送消息时 App.tsx 把 user 消息与 AI 占位消息同一批次加入,最后一条是
 * role='ai' 的占位,不能按「最后一条是 user」判定;改为检查新增消息中是否含 user。
 * 用 flush:'post'(DOM 提交后 scrollHeight 已含新消息)并追加一帧双保险:
 * 首 chunk 到来前没有新的 messages 变化触发再次滚动,必须一次到位,
 * 否则会停在"差一点"的位置。 */
watch(
  () => props.messages,
  (msgs) => {
    const len = msgs.length;
    if (len > prevLen) {
      const added = msgs.slice(prevLen);
      if (added.some((m) => m.role === 'user')) {
        follow = true;
        const el = containerRef.value;
        if (el) {
          el.scrollTop = el.scrollHeight;
          atBottom.value = true;
          /* 布局完全稳定后再确保一次到底(双保险) */
          requestAnimationFrame(() => {
            if (el && el.scrollTop < el.scrollHeight - el.clientHeight - 2) {
              el.scrollTop = el.scrollHeight;
            }
          });
        }
      }
    }
    prevLen = len;
  },
  { flush: 'post' }
);

/* 滚动处理:区分"用户主动滚动"与"内容高度变化导致的被动位移"。
 * 仅流式接收期间维护自动跟随;平时(无新内容)只更新"滚动到底部"按钮状态,
 * 不做跟随判定,节省性能。
 *  - 内容高度不变时 scrollTop 减小 = 用户主动上滑(滚轮向上/拖拽滚动条/键盘)
 *    → 取消跟随;滚回底部附近 → 恢复跟随
 *  - 内容高度变化(打字机增长/流式渲染布局波动)且正在跟随 → 不被视为用户滚动,
 *    直接滚回新底部(覆盖浏览器对 scrollTop 的 clamp 回拉,消除悬空) */
const handleScroll = () => {
  const el = containerRef.value;
  if (!el) return;
  const st = el.scrollTop;
  const nearBottom = el.scrollHeight - st - el.clientHeight < 40;
  atBottom.value = nearBottom;
  /* 非流式期间不维护自动跟随(节省性能) */
  if (!anyLive.value) return;
  const scrollH = el.scrollHeight;
  const contentChanged = Math.abs(scrollH - lastScrollH) > 2;
  lastScrollH = scrollH;
  if (!contentChanged) {
    /* 内容没变:scrollTop 变化只可能来自用户操作 */
    const delta = st - lastScrollTop;
    if (delta < -1) {
      /* 用户向上滚动 → 取消自动跟随 */
      follow = false;
    } else if (nearBottom) {
      /* 用户滚回底部 → 恢复自动跟随 */
      follow = true;
    }
  } else if (follow) {
    /* 内容高度变化且正在跟随:滚回新底部,不被视为用户滚动 */
    el.scrollTop = el.scrollHeight;
    atBottom.value = true;
    lastScrollTop = el.scrollTop;
    return;
  }
  lastScrollTop = st;
};

const scrollToBottom = () => {
  const el = containerRef.value;
  if (!el) return;
  el.scrollTop = el.scrollHeight;
  follow = true;
  atBottom.value = true;
};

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
    <div class="flex-1 overflow-y-auto px-[22px] pt-[18px] pb-2.5 flex flex-col gap-4 scroll" ref="containerRef" @scroll="handleScroll">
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
        :tool-display="toolDisplay"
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
