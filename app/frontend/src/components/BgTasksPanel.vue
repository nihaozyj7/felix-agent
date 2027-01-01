/**
 * 后台任务面板(命令工具 background:true 启动的长驻进程)。
 *
 * 数据由 App 的 useBgTasks 轮询维护(ListBackgroundTasks)、本组件只做展示与交互:
 * 运行中的任务排前面并可「结束」,已退出的保留在列表里供确认退出码。
 * 面板打开期间自行每秒刷新一次「已运行时长」,不牵动父组件重渲染。
 * 位置由 useViewportPanel 按「触发按钮矩形 + 视口尺寸」算(见 PlanPanel 的同名说明)。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { WailsBgTask } from '../wails.d';
import { formatDuration } from '../utils/duration';
import { useViewportPanel } from '../composables/useViewportPanel';
import FelixScene from './FelixScene.vue';
import FelixHint from './FelixHint.vue';

const props = defineProps<{
  tasks: WailsBgTask[];
  /** 正在结束的任务 id(空串 = 无进行中的结束请求) */
  busyId: string;
  /** 上一次结束失败的提示(空串 = 无) */
  error: string;
  /** 弹出方向:up = 面板挂在触发按钮上方(状态栏在窗口底部),down = 下方(顶栏按钮) */
  direction?: 'up' | 'down';
  /** 定位基准:触发按钮 */
  anchor?: HTMLElement | null;
  onKill: (taskId: string) => void;
  onClose: () => void;
}>();

/** 面板位置:方向由 direction 决定,期望宽 440 */
const { style: panelStyle } = useViewportPanel({
  anchor: computed(() => props.anchor),
  width: 440,
  maxHeight: 460,
  direction: props.direction === 'down' ? 'down' : 'up',
});

/* 运行时长每秒走一格:只在面板打开时计时(面板由 v-if 控制,卸载即清) */
const nowMs = ref(Date.now());
let ticker: number | undefined;
onMounted(() => {
  ticker = window.setInterval(() => (nowMs.value = Date.now()), 1000);
});
onBeforeUnmount(() => {
  if (ticker !== undefined) window.clearInterval(ticker);
});

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));

/** 运行中的任务数(标题用) */
const runningCount = () => props.tasks.filter((t) => t.running).length;

/**
 * 头部形象跟着真实的后台任务状态走:结束失败 → 垂耳委屈;有在跑的 → 敲键盘;
 * 全部正常退出 → 完成图;有非零退出码 → 异常图;没有任务时不占位(交给下面的空状态提示)。
 */
const headScene = computed<'err' | 'type' | 'done' | null>(() => {
  if (!props.tasks.length) return null;
  if (props.error) return 'err';
  if (props.tasks.some((t) => t.running)) return 'type';
  return props.tasks.some(t => t.exitCode !== 0) ? 'err' : 'done';
});
</script>

<template>
  <div class="fixed inset-0 z-30" v-dismiss="onClose" />
  <div
    class="fixed z-40 flex flex-col bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
    :style="panelStyle"
    role="dialog"
    aria-label="后台任务"
  >
    <div class="flex-none flex items-center gap-2 px-3 py-2 border-b border-border">
      <FelixScene v-if="headScene" compact :scene="headScene" class="size-9" />
      <span class="flex-none text-xs font-semibold">后台任务</span>
      <span class="min-w-0 truncate text-[11px] text-text-secondary">
        {{ runningCount() > 0 ? `运行中 ${runningCount()} 个` : '没有运行中的任务' }}
      </span>
      <div class="flex-1"></div>
      <button
        class="w-6 h-6 rounded flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="关闭"
        aria-label="关闭后台任务面板"
        @click="onClose"
      >
        ✕
      </button>
    </div>
    <div v-if="error" class="flex-none px-3 py-1.5 text-[11px] text-error bg-error/10">{{ error }}</div>
    <div class="flex-1 min-h-0 overflow-y-auto p-1.5 scroll max-h-[360px] task-scroll">
      <div v-if="tasks.length === 0" class="hint-art">
        <FelixHint
          scene="type"
          title="当前对话没有后台任务"
          detail="模型用 background:true 执行的命令会出现在这里"
        />
      </div>
      <div
        v-for="t in tasks"
        :key="t.id"
        class="flex items-start gap-2 px-2 py-2 rounded hover:bg-hover-overlay"
      >
        <span
          class="flex-none mt-0.5 text-[10px] leading-4 rounded px-1.5"
          :class="t.running ? 'text-success bg-[rgba(30,142,90,0.15)]' : 'text-text-secondary bg-hover-overlay'"
        >{{ t.running ? '运行中' : '已退出' }}</span>
        <div class="flex-1 min-w-0">
          <div class="text-xs text-text font-mono truncate" :title="t.command">{{ t.command }}</div>
          <div class="text-[11px] text-text-secondary mt-0.5">
            pid {{ t.pid }} ·
            <template v-if="t.running">已运行 {{ formatDuration(nowMs - t.startedMs) }}</template>
            <template v-else>退出码 {{ t.exitCode }}</template>
            <span class="opacity-60"> · {{ t.id }}</span>
          </div>
        </div>
        <button
          v-if="t.running"
          class="flex-none px-2 h-6 rounded text-[11px] border border-border text-text-secondary hover:bg-hover-overlay hover:text-error disabled:opacity-45 disabled:cursor-default"
          :disabled="!!busyId"
          :title="`结束任务 ${t.id}`"
          @click="onKill(t.id)"
        >
          {{ busyId === t.id ? '结束中…' : '结束' }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 窄窗口时面板会被 useViewportPanel 收到最窄 220px:先把空状态插画收起,让提示文字占满宽度 */
.task-scroll {
  container-type: inline-size;
}
@container (width < 300px) {
  .hint-art :deep(.scene) {
    display: none;
  }
}
</style>
