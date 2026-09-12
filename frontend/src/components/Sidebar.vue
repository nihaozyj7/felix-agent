<script setup lang="ts">
import { computed } from 'vue';
import type { CSSProperties } from 'vue';
import type { Conversation } from '../types';
import { GROUP_ORDER } from '../types';
import { ChatBubbleIcon, FolderIcon, XSmallIcon } from './icons';

const props = defineProps<{
  conversations: Conversation[];
  activeId: string | null;
  /** 等待用户操作的对话集合(工具授权确认 / ask_user 表单待回答) */
  waitingIds?: Set<string>;
  style?: CSSProperties;
  onOpenFolder: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
}>();

/** 按分组顺序预分组,只保留有内容的组(避免模板里重复 filter) */
const groups = computed(() =>
  GROUP_ORDER.map((g) => ({ name: g, items: props.conversations.filter((c) => c.group === g) })).filter(
    (x) => x.items.length > 0
  )
);

/** 该对话是否有流式回复在进行(接收或打字机播放中)→ 左侧流动光条 + 时间前呼吸圆点 */
const convActive = (c: Conversation) => !!c.messages?.some((m) => m.streaming);

/** 该对话是否在等待用户操作(工具授权确认 / 表单待回答)→ 优先于运行中状态显示 */
const convWaiting = (c: Conversation) => !!props.waitingIds?.has(c.id);
</script>

<template>
  <aside class="w-[280px] flex-none bg-sidebar flex flex-col min-h-0" :style="style">
    <div class="px-2.5 pt-2.5 pb-1.5 flex gap-2">
      <button
        class="flex-1 flex items-center justify-center gap-1.5 h-8 rounded border border-border text-[13px] leading-none text-text transition-colors hover:bg-hover-overlay hover:border-status"
        title="打开文件夹(新工作区与新对话)"
        aria-label="打开文件夹"
        @click="onOpenFolder"
      >
        <FolderIcon class="shrink-0" />
        <span>打开文件夹</span>
      </button>
      <button
        class="flex-1 flex items-center justify-center gap-1.5 h-8 rounded border border-border text-[13px] leading-none text-text transition-colors hover:bg-hover-overlay hover:border-status"
        @click="onNew"
      >
        <ChatBubbleIcon class="shrink-0" />
        <span>新对话</span>
      </button>
    </div>
    <nav class="flex-1 overflow-y-auto px-1.5 pb-2.5 min-h-0 scroll">
      <div v-if="conversations.length === 0" class="px-3 py-6 text-center text-[13px] text-text-secondary">
        还没有对话,点上方新建吧
      </div>
      <template v-else>
        <div v-for="g in groups" :key="g.name" class="mt-2.5 first:mt-1">
          <div class="flex items-center justify-between px-1.5 pb-1 text-[11px] tracking-[0.02em] text-text-secondary">
            <span>{{ g.name }}</span>
          </div>
          <button
            v-for="c in g.items"
            :key="c.id"
            class="group relative flex flex-col gap-0.5 w-full text-left px-2 py-1.5 mb-0.5 rounded border-l-2 border-transparent font-bubble transition-colors"
            :class="[
              c.id === activeId ? 'bg-active-bg border-l-active-border hover:bg-active-bg-hover' : 'hover:bg-hover-overlay',
              convWaiting(c) ? 'conv-waiting' : convActive(c) ? 'conv-running' : '',
            ]"
            @click="onSelect(c.id)"
          >
            <!-- 运行中:左侧流动光条(表达持续进行中) -->
            <span v-if="convActive(c) && !convWaiting(c)" class="conv-run-bar" title="正在生成" aria-hidden="true" />
            <!-- 等待用户操作:琥珀色呼吸边框 + 暂停徽标 -->
            <span v-if="convWaiting(c)" class="run-orbit-wait" title="等待你的操作" aria-hidden="true" />
            <span
              v-if="convWaiting(c)"
              class="conv-wait-badge"
              title="等待你的操作"
              aria-label="等待你的操作"
            ><i /><i /></span>
            <div class="flex items-center justify-between gap-2 w-full min-w-0">
              <span class="text-[13px] font-medium leading-[1.4] whitespace-nowrap overflow-hidden text-ellipsis pr-[22px]">{{ c.title }}</span>
              <span class="flex-none flex items-center gap-1.5 text-[10px] tracking-[0.01em] text-text-secondary whitespace-nowrap pr-[22px]">
                <span class="conv-status-dot" :class="convActive(c) && !convWaiting(c) ? 'run' : ''" aria-hidden="true" />
                {{ c.time }}
              </span>
            </div>
            <span
              class="absolute right-1 top-1/2 -translate-y-1/2 w-5 h-5 rounded-[3px] flex items-center justify-center text-text-secondary opacity-0 group-hover:opacity-100 focus-visible:opacity-100 transition-opacity hover:bg-[rgba(255,0,0,0.12)] hover:text-error"
              role="button"
              tabindex="0"
              aria-label="删除对话"
              @click.stop="onDelete(c.id)"
              @keydown.enter.prevent.stop="onDelete(c.id)"
              @keydown.space.prevent.stop="onDelete(c.id)"
            >
              <XSmallIcon />
            </span>
          </button>
        </div>
      </template>
    </nav>
  </aside>
</template>

<style scoped>
/* 运行中对话项:左侧「流动光条」+ 时间前呼吸圆点(取代原粒子沿边框环绕的重光效)。
 * 光条:2px 竖条压在对话项预留的左边缘(border-l-2 的位置),底色是低饱和状态色,
 *       一段更亮的光带自上而下匀速流过 —— 读作"正在进行中",余光也能注意到;
 * 圆点:6px,--status 色,与执行步骤进行中点(.step-meta .dot.running)同色,
 *       脉冲同源(缩放 + 淡出,同 .ask-wait-dot / .stream-cursor)。
 * 颜色全部取自主题变量(--status),深浅主题自动适配,不写死颜色。 */
.conv-running {
  position: relative;
}
.conv-run-bar {
  position: absolute;
  left: -2px;
  top: 0;
  bottom: 0;
  width: 2px;
  border-radius: 2px;
  overflow: hidden;
  background: color-mix(in srgb, var(--status) 32%, transparent);
  pointer-events: none;
}
/* 流动光带:高度略小于竖条、两端透明(进出都不生硬);linear 保证匀速无停顿 */
.conv-run-bar::after {
  content: "";
  position: absolute;
  left: 0;
  right: 0;
  top: 0;
  height: 45%;
  background: linear-gradient(to bottom, transparent, var(--status) 60%, transparent);
  animation: run-sweep 1.5s linear infinite;
}
@keyframes run-sweep {
  from {
    transform: translateY(-100%);
  }
  to {
    transform: translateY(222%);
  }
}
/* 时间前的状态圆点:空闲/运行中/等待操作共用同一占位(空闲时透明),
 * 避免状态来去时时间文字左右跳动 */
.conv-status-dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  opacity: 0;
}
.conv-status-dot.run {
  background: var(--status);
  animation: conv-breathe 1.2s ease-in-out infinite;
}
/* 圆点呼吸:缩放 + 透明度,与工具授权条/表单面板的等待点同参数 */
@keyframes conv-breathe {
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.55);
  }
}

/* 等待用户操作(工具授权/表单待回答):琥珀色呼吸光晕边框,与运行中的绿色环绕区分 */
.conv-waiting {
  position: relative;
}
.run-orbit-wait {
  position: absolute;
  inset: -1px;
  border-radius: 5px;
  border: 1.5px solid var(--warning);
  box-shadow: 0 0 6px 0.5px color-mix(in srgb, var(--warning) 45%, transparent);
  animation: wait-breathe 1.6s ease-in-out infinite;
  pointer-events: none;
}
/* 暂停徽标:双竖条,琥珀色,呼吸同步 */
.conv-wait-badge {
  position: absolute;
  right: 3px;
  top: 50%;
  transform: translateY(-50%);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 1.5px;
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: var(--warning);
  animation: wait-breathe 1.6s ease-in-out infinite;
  pointer-events: none;
}
.conv-wait-badge i {
  display: block;
  width: 1.5px;
  height: 5px;
  border-radius: 1px;
  background: var(--bg);
}
@keyframes wait-breathe {
  0%, 100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}
</style>
