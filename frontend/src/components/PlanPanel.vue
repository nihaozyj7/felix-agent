/**
 * 任务面板(工作区 plan.md 的只读清单)。
 *
 * 数据由 App 的 usePlanTasks 轮询维护(ReadPlanTasks)、本组件只做展示:
 * 顶部是目标/假设/未验证项三行摘要,下面逐条列出任务的勾选态与验证方式。
 * **只读**:勾选状态由模型(或用户的编辑器)改 plan.md 决定,面板不写回文件。
 *
 * 位置由 useViewportPanel 按「状态栏按钮矩形 + 视口尺寸」算(fixed),窗口变窄时收窄并
 * 夹在视口内——不能写死 absolute right-0:那个按钮不在窗口右端,窄窗口下面板左半截会被裁掉。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue';
import type { WailsPlanSnapshot } from '../wails.d';
import { useViewportPanel } from '../composables/useViewportPanel';
import { CheckIcon } from './icons';

const props = defineProps<{
  plan: WailsPlanSnapshot;
  /** 定位基准:状态栏上的「任务」按钮(面板挂在它上方) */
  anchor?: HTMLElement | null;
  onClose: () => void;
}>();

/** 面板位置:向上弹、期望宽 460 */
const { style: panelStyle } = useViewportPanel({
  anchor: computed(() => props.anchor),
  width: 460,
  maxHeight: 520,
  direction: 'up',
});

/** 完成进度(0~100;没有任务条目不画进度) */
const pct = computed(() => {
  const total = props.plan.tasks.length;
  return total > 0 ? Math.round((props.plan.done / total) * 100) : 0;
});
const allDone = computed(() => props.plan.tasks.length > 0 && props.plan.done === props.plan.tasks.length);

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <div class="fixed inset-0 z-30" @click="onClose" />
  <div
    class="fixed z-40 flex flex-col bg-bg border border-border rounded-card shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
    :style="panelStyle"
    role="dialog"
    aria-label="任务面板"
  >
    <div class="flex-none flex items-center gap-2 px-3 py-2 border-b border-border">
      <span class="text-xs font-semibold">任务面板</span>
      <span class="num mono text-[11px] text-text-secondary">{{ plan.done }}/{{ plan.tasks.length }}</span>
      <span
        v-if="allDone"
        class="text-[10px] leading-4 px-1.5 rounded text-success bg-[rgba(30,142,90,0.15)]"
      >全部完成</span>
      <div class="flex-1"></div>
      <button
        class="w-6 h-6 rounded-ctrl flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="关闭"
        aria-label="关闭任务面板"
        @click="onClose"
      >
        ✕
      </button>
    </div>

    <!-- 进度条:一次性把「还剩几条」摆出来,不用逐行数 -->
    <div v-if="plan.tasks.length > 0" class="flex-none px-3 pt-2">
      <div class="h-1.5 rounded-full bg-progress-track overflow-hidden">
        <div
          class="h-full rounded-full transition-[width] duration-300"
          :class="allDone ? 'bg-success' : 'bg-status'"
          :style="{ width: `${pct}%` }"
        />
      </div>
    </div>

    <div v-if="plan.error" class="flex-none px-3 py-1.5 text-[11px] text-danger bg-[rgba(255,0,0,0.08)]">{{ plan.error }}</div>

    <div class="flex-1 min-h-0 overflow-y-auto p-1.5 scroll">
      <!-- 目标/假设/未验证项:头部三行摘要,缺哪个就不显示哪行 -->
      <div v-if="plan.goal || plan.assume || plan.unverified" class="px-2 py-1.5">
        <div v-if="plan.goal" class="text-[11px] leading-5">
          <span class="text-text-secondary">目标</span>
          <span class="text-text ml-1.5">{{ plan.goal }}</span>
        </div>
        <div v-if="plan.assume" class="text-[11px] leading-5">
          <span class="text-text-secondary">假设</span>
          <span class="text-text-secondary ml-1.5">{{ plan.assume }}</span>
        </div>
        <div v-if="plan.unverified" class="text-[11px] leading-5">
          <span class="text-text-secondary">未验证项</span>
          <span class="text-text-secondary ml-1.5">{{ plan.unverified }}</span>
        </div>
      </div>

      <div v-if="plan.tasks.length === 0" class="px-3 py-8 text-center text-[13px] text-text-secondary">
        plan.md 里还没有任务条目<br />
        <span class="text-[11px] opacity-70">模型按「- [ ] R1: 行为 | 验证: … | 依赖: -」登记待办</span>
      </div>

      <div
        v-for="t in plan.tasks"
        :key="t.id"
        class="flex items-start gap-2 px-2 py-1.5 rounded-ctrl hover:bg-hover-overlay"
      >
        <!-- 只读勾选框:完成态由 plan.md 里的 [x] 决定 -->
        <span
          class="flex-none mt-0.5 w-3.5 h-3.5 rounded-xs border flex items-center justify-center"
          :class="t.done ? 'bg-success border-success text-white' : 'border-border'"
          :aria-label="t.done ? '已完成' : '未完成'"
        >
          <CheckIcon v-if="t.done" />
        </span>
        <div class="flex-1 min-w-0">
          <div class="flex items-baseline gap-1.5">
            <span class="num mono text-[11px] text-text-secondary flex-none">{{ t.id }}</span>
            <span
              class="text-xs text-text break-words"
              :class="t.done ? 'line-through opacity-55' : ''"
            >{{ t.text || '(未写行为描述)' }}</span>
          </div>
          <div v-if="t.verify || (t.dep && t.dep !== '-')" class="text-[11px] text-text-secondary mt-0.5 break-words">
            <span v-if="t.verify">验证: {{ t.verify }}</span>
            <span v-if="t.verify && t.dep && t.dep !== '-'" class="opacity-50"> · </span>
            <span v-if="t.dep && t.dep !== '-'">依赖: {{ t.dep }}</span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
