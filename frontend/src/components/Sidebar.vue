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

/** 该对话是否有流式回复在进行(接收或打字机播放中)→ 显示活跃绿点 */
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
            <!-- 运行中:边框高亮 + 等大粒子沿边框环绕 -->
            <span v-if="convActive(c) && !convWaiting(c)" class="run-orbit" title="正在生成" aria-hidden="true" />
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
/* 运行中对话项:边框高亮 + 等大小粒子沿边框(矩形周长)环绕。
 * 用 offset-path: rect() 让粒子沿矩形路径做恒定线速度运动——
 * conic-gradient 按角度匀速,贴在长方形边框上时经过短边/长边视觉快慢不一,
 * 观感像"从中点开始/结束";rect() 路径从左上角出发,动画反向播放即逆时针
 * (左上→左下→右下→右上→回左上),每圈都从角落出发回到角落。
 * 两颗粒子等大、相位错开半圈,读作"绕着转圈"而非彗尾;
 * 边框用低饱和成功色描线,与等待态的琥珀色呼吸边框区分,
 * 多个运行中条目并列时边界也更清晰。
 * WebView2(Chromium 116+)支持 offset-path 的 rect() 基本形状。 */
.conv-running {
  position: relative;
}
.run-orbit {
  position: absolute;
  inset: -1px;
  border-radius: 5px;
  border: 1.5px solid color-mix(in srgb, var(--success) 55%, transparent);
  pointer-events: none;
}
/* 两颗等大粒子,半圈相位差(负延迟)均匀环绕 */
.run-orbit::before,
.run-orbit::after {
  content: "";
  position: absolute;
  left: 0;
  top: 0;
  width: 3.5px;
  height: 3.5px;
  margin: -1.75px;
  border-radius: 50%;
  background: var(--stat-in);
  box-shadow: 0 0 5px 1px color-mix(in srgb, var(--success) 60%, transparent);
  offset-path: rect(0 auto auto 0 round 5px);
  offset-rotate: 0deg;
  animation: run-travel 2.4s linear infinite reverse;
}
.run-orbit::after {
  animation-delay: -1.2s;
}
@keyframes run-travel {
  from {
    offset-distance: 0%;
  }
  to {
    offset-distance: 100%;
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
