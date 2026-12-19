<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { ChatBubbleIcon, CompressIcon, ContextGaugeIcon, ContextIcon, FolderIcon, ListIcon, RunIcon, TokenIcon } from './icons';
import { BotIcon } from './icons';
import BgTasksPanel from './BgTasksPanel.vue';
import CollabPanel from './CollabPanel.vue';
import PlanPanel from './PlanPanel.vue';
import CompactProgress from './CompactProgress.vue';
import type { WailsBgTask, WailsPlanSnapshot } from '../wails.d';
import type { CollabUsage, CompactRunState, ConversationUsage } from '../types';
import { contextLimitFor, resolveContextLimit, fmtTokens } from '../utils/context';
import type { ModelContexts } from '../utils/context';

const props = defineProps<{
  model: string;
  messageCount: number;
  group: string;
  hasConversation: boolean;
  /** 当前对话工作区路径 */
  workspace: string;
  /** 当前对话累计 token 用量(每次请求结束累加) */
  usage?: ConversationUsage;
  /** 按模型的上下文配置(模型名 → {输入, 输出}):输入上限用于占比与压缩判定 */
  modelContexts: ModelContexts;
  /** 上下文压缩阈值(%):占比达到后警示(超阈值时 Go 端会自动压缩旧消息) */
  compressThreshold: number;
  /** 本轮预算口径(Go 每轮下发;有值时阈值刻度按后端口径绘制) */ ctxBudget?: any;
  /** 当前对话的压缩运行态(App 层维护,面板关掉也在):有值时状态栏常驻显示进度 */
  compactRun?: CompactRunState | null;
  /** 停止当前对话的手动压缩 */
  onCancelCompact?: () => void;
  /** 点击工作区 → 在资源管理器中打开 */
  onOpenWorkspace: () => void;
  /** 当前对话的后台任务(命令工具 background:true 的长驻进程):状态指示器 + 点开的任务列表 */
  bgTasks?: WailsBgTask[];
  /** 运行中的后台任务数(指示器徽标) */
  bgRunningCount?: number;
  /** 正在结束的任务 id */
  bgBusyId?: string;
  bgError?: string;
  onKillBgTask?: (taskId: string) => void;
  /** 当前对话工作区的任务清单(plan.md;null = 没有 plan.md,不显示任务面板入口) */
  plan?: WailsPlanSnapshot | null;
  /** 当前对话 id(协同面板按它拉归属的 agent 列表) */
  convId?: string;
  /** 协同 agent 里还在干活的数量(运行中 + 待命):按钮上的数字 */
  collabLive?: number;
  /** 该对话尚未销毁的协同 agent 数量:为 0 时整个入口不显示(没有就不占地方) */
  collabTotal?: number;
  /** 主对话正在等待协同事件时的文案(空 = 没在等):按钮上打脉冲点,一眼看出它卡在等 */
  collabWait?: string;
  /** 该对话全部协同 agent 的累计用量:总 token 与缓存命中率按「当前对话总消耗」合并统计 */
  collabUsage?: CollabUsage | null;
}>();

/** 截断长路径:保留头尾 */
function shortPath(p: string, n = 30): string {
  if (p.length <= n) return p;
  const head = p.slice(0, Math.ceil(n * 0.6));
  const tail = p.slice(-Math.floor(n * 0.4));
  return `${head}…${tail}`;
}

/* 上下文占比 = 最近一次请求的输入 token ÷ 模型上下文上限。
 * 上限按模型解析(设置里单独设的输入上限 → 内置模型表 → 默认 128K 兜底),
 * 与 Go 端压缩判定同口径,进度条与统计恒显示,不再整块消失;
 * estimated = 该上限为估算值(tooltip 中标注,提示可在设置 → 模型列表里指定具体值)。 */
/* 协同 agent 的用量合并进「当前对话的总消耗」(用户明确要求):总 token、输入、
 * 缓存命中都把协同 agent 算进去 —— 那才是这个对话烧掉的钱。上下文占比不合并:
 * 每个 agent 有自己的窗口与水位,把它们的输入拼进同一个百分比没有物理意义。 */
const collabUsage = computed<CollabUsage | null>(() => {
  const c = props.collabUsage;
  return c && (c.promptTokens > 0 || c.completionTokens > 0) ? c : null;
});
const merged = computed<ConversationUsage>(() => {
  const u = props.usage;
  const c = collabUsage.value;
  return {
    inputTokens: (u?.inputTokens || 0) + (c?.promptTokens || 0),
    /* 上下文占比只认主对话最近一次请求的输入量 */
    lastInputTokens: u?.lastInputTokens ?? u?.inputTokens ?? 0,
    cacheHitTokens: (u?.cacheHitTokens || 0) + (c?.cacheHitTokens || 0),
    outputTokens: (u?.outputTokens || 0) + (c?.completionTokens || 0),
    thinkingTokens: (u?.thinkingTokens || 0) + (c?.reasoningTokens || 0),
  };
});
const limit = computed(() => resolveContextLimit(props.model, props.modelContexts));
const estimated = computed(() => contextLimitFor(props.model, props.modelContexts) === null);
const used = computed(() => merged.value.inputTokens);
const lastIn = computed(() => merged.value.lastInputTokens);
const pct = computed(() => {
  const l = limit.value;
  return l && l > 0 ? Math.min(100, (lastIn.value / l) * 100) : null;
});
/* 阈值附近(阈值-10% 至阈值)为警示区,达到阈值进入超限态 */
/* 警示区 = 触发点前 10 个百分点(见 triggerPct) */
/* 触发点(窗口占比):引擎按「实际输入(固定开销 + 消息估算)÷ 完整上下文窗口 ≥ 阈值%」判定压缩,
 * 后端阈值线就是「窗口 × 阈值%」,除回同一窗口必然等于阈值本身,所以刻度一律按设置百分比绘制。
 * 不能用 ctx_budget 里的 trigger ÷ 当前窗口换算:trigger 是请求开始时的窗口快照,对话中途
 * 改了输入上下文(或切了模型)后,旧触发点除新窗口会画到 35% 这种错位位置。 */
const triggerPct = computed(() => props.compressThreshold);
/* 说明:窗口里仍要留出输出预留(可发送预算 < 窗口),若消息量先撑满可发送预算,
 * 引擎会提前压缩一次兜底(极少见,阈值设得很高时才会遇到)。
 *
 * 后端口径是「本轮开始时」的窗口快照:窗口前后不一致(中途改设置/切模型)时不再展示旧数字,
 * 只提示等下一轮刷新,避免拿旧窗口的固定开销/预算解释新窗口的进度条。 */
const budgetStale = computed(() => {
  const b = props.ctxBudget;
  return !!b && b.limit > 0 && limit.value > 0 && b.limit !== limit.value;
});
const budgetDetail = computed(() => {
  const b = props.ctxBudget;
  if (!b || !b.trigger) return '';
  if (budgetStale.value) {
    return `\n后端口径待下一轮刷新(上次请求窗口 ${fmtTokens(b.limit)},当前 ${fmtTokens(limit.value)})`;
  }
  const msgPart = Math.max(0, b.trigger - b.fixed);
  return `\n后端口径:固定开销 ${fmtTokens(b.fixed)} / 消息预算 ${fmtTokens(b.budget)} / 本轮估算 ${fmtTokens(b.est)}` +
    `\n触发点:窗口占用 ${fmtTokens(b.trigger)}(固定开销 ${fmtTokens(b.fixed)} + 消息 ${fmtTokens(msgPart)});可发送预算 ${fmtTokens(b.budget)}`;
});
const ctxState = computed(() => {
  const p = pct.value;
  if (p === null) return null;
  return p >= triggerPct.value ? 'over' : p >= triggerPct.value - 10 ? 'warn' : 'ok';
});
/* 缓存命中率 = 累计命中输入 token ÷ 累计输入 token(含协同 agent) */
const cachePct = computed(() =>
  merged.value.inputTokens > 0
    ? Math.min(100, (merged.value.cacheHitTokens / merged.value.inputTokens) * 100)
    : null
);
/* 有实际用量才显示统计区 */
const showTokens = computed(
  () =>
    props.hasConversation &&
    (merged.value.inputTokens > 0 || merged.value.outputTokens > 0)
);
const totalTokens = computed(() => merged.value.inputTokens + merged.value.outputTokens);

/* 压缩进度:运行态来自 App 层(按对话保存,面板关掉也在跑),这里只负责每秒刷新
 * 显示与「点开看明细」。之前状态栏只会显示一句静态「压缩中」,且每次进度事件都
 * 把起始时间重置成当前时刻 —— 秒数永远从头数,压缩结束也没有事件清掉它。 */
const nowMs = ref(Date.now());
const tickTimer = ref<number | null>(null);
onMounted(() => {
  tickTimer.value = window.setInterval(() => (nowMs.value = Date.now()), 1000);
});
onUnmounted(() => {
  if (tickTimer.value !== null) window.clearInterval(tickTimer.value);
});

const run = computed<CompactRunState | null>(() => props.compactRun || null);
const runRunning = computed(() => !!run.value && !run.value.finished);
/** 结束后只保留 8 秒结果快照(用户选了「状态栏留结果」),之后退回普通阈值提示 */
const showRun = computed(() => {
  const r = run.value;
  if (!r) return false;
  if (!r.finished) return true;
  return nowMs.value - (r.startedAt + (r.durationMs || 0)) < 8000;
});
const runSeconds = computed(() => {
  const r = run.value;
  if (!r) return 0;
  const end = r.finished ? r.startedAt + (r.durationMs || 0) : nowMs.value;
  return Math.max(0, Math.round((end - r.startedAt) / 1000));
});
const runLabel = computed(() => {
  const r = run.value;
  if (!r) return '';
  if (!r.finished) return `压缩中${r.total > 0 && r.done > 0 ? ` ${r.done}/${r.total} 段` : ''} · ${runSeconds.value}s`;
  if (r.canceled) return '压缩已取消';
  if (r.error) return '压缩失败';
  const n = r.removed || r.coveredCount || 0;
  return n > 0 ? `已压缩 ${n} 条` : '压缩完成';
});
const runTitle = computed(() => {
  const r = run.value;
  if (!r) return '';
  const lines = [
    `${r.source === 'auto' ? '自动' : '手动'}压缩上下文(${runRunning.value ? `已用时 ${runSeconds.value} 秒` : `用时 ${runSeconds.value} 秒`})`,
    r.text || '',
    !r.finished && r.source === 'manual' ? '点击查看进度并停止压缩' : '',
  ];
  return lines.filter(Boolean).join('\n');
});
const runPanelOpen = ref(false);
const runBtnEl = ref<HTMLButtonElement | null>(null);
watch(showRun, (v) => {
  if (!v) runPanelOpen.value = false;
});

/* 任务面板:工作区 plan.md 存在时出现入口,点开向上弹出(与后台任务同一套交互)。
 * 文件被删除(收尾)后 plan 变 null:入口消失,展开中的面板同时收起。
 * 面板自己按按钮矩形 + 视口尺寸定位(useViewportPanel),这里只管把按钮元素交给它。 */
const planPanelOpen = ref(false);
const planBtnEl = ref<HTMLButtonElement | null>(null);
const togglePlanPanel = () => {
  planPanelOpen.value = !planPanelOpen.value;
};
const planAllDone = computed(() => {
  const p = props.plan;
  return !!p && p.tasks.length > 0 && p.done === p.tasks.length;
});
watch(
  () => props.plan,
  (p) => {
    if (!p) planPanelOpen.value = false;
  },
);

/* 后台任务面板:点状态栏指示器向上弹出(面板在 BgTasksPanel 里,方向由 direction 指定) */
const bgPanelOpen = ref(false);
const bgBtnEl = ref<HTMLButtonElement | null>(null);
const toggleBgPanel = () => {
  bgPanelOpen.value = !bgPanelOpen.value;
};
/* 任务清空(全部退出/被结束)后自动收起,避免下次出现任务时残留展开态 */
watch(
  () => props.bgTasks?.length ?? 0,
  (n) => {
    if (n === 0) bgPanelOpen.value = false;
  },
);

/* 协同 agent 入口:只在「这个对话有未销毁的协同 agent」时出现——
 * 没有 agent 的对话不该多占一格状态栏(用户明确要求)。面板自下向上弹,
 * 与任务/后台任务同一套交互(useViewportPanel 钳制位置)。
 * 全部销毁后入口自动消失,展开中的面板同时收起。 */
const collabPanelOpen = ref(false);
const collabBtnEl = ref<HTMLButtonElement | null>(null);
const toggleCollabPanel = () => {
  collabPanelOpen.value = !collabPanelOpen.value;
};
watch(
  () => props.collabTotal ?? 0,
  (n) => {
    if (n === 0) collabPanelOpen.value = false;
  },
);
/** 指示器区(协同 / 进度 / 后台)各自的「成立」条件,供模板与分隔线共用。 */
const hasCollab = computed(() => (props.collabTotal ?? 0) > 0);
const hasPlan = computed(() => !!props.plan);
const hasBg = computed(() => (props.bgTasks?.length ?? 0) > 0);
/** 指示器区整体是否有内容:决定它与数据区之间的收口线是否显示。 */
const hasIndicators = computed(() => hasCollab.value || hasPlan.value || hasBg.value);
const collabTitle = computed(() => {
  const live = props.collabLive ?? 0;
  const total = props.collabTotal ?? 0;
  const head = live > 0 ? `协同 agent:${live} 个在干活(共 ${total} 个)` : `协同 agent:${total} 个(都没在跑)`;
  const waiting = (props.collabWait || '').trim();
  const tail = waiting ? `\n主对话正在${waiting}\n点击查看状态与消息往来` : '\n点击查看状态与消息往来';
  return `${head}${tail}`;
});
</script>

<template>
  <!-- 不画上边框:状态栏底色(--sidebar)与上方对话区(--pane)本身有色差,分界靠底色差 + 对话区圆角自然形成 -->
  <footer class="h-[33px] p-[5px] flex-none flex items-center gap-1 bg-sidebar text-[11px] text-text-secondary select-none relative z-30">
    <!-- 左区:工作区路径 -->
    <div class="flex items-center gap-1 min-w-0">
      <button
        class="sb-btn max-w-[min(300px,26vw)] overflow-hidden text-ellipsis cursor-pointer transition-colors hover:bg-hover-overlay hover:text-text active:bg-hover-overlay-strong disabled:cursor-default disabled:hover:bg-transparent disabled:hover:text-text-secondary disabled:active:bg-transparent max-[760px]:hidden"
        :title="workspace ? `打开工作区: ${workspace}` : '尚未创建工作区'"
        :disabled="!workspace"
        @click="onOpenWorkspace"
      >
        <FolderIcon />
        <span class="num mono sb-t">{{ workspace ? shortPath(workspace) : '无工作区' }}</span>
      </button>
    </div>

    <!-- 右区:用量信息(纯状态显示,不可点击) + 后台任务(可点开管理) -->
    <div class="flex items-center gap-1 ml-auto min-w-0">
      <!-- 竖线口径:只在「指示器之间」与「数据区之间」画,指示器区最前面那条不画
           (它左边是工作区路径与一段空白,再画一条就是孤线,用户明确要求去掉);
           指示器区整体与数据区之间保留一条收口线。所以缺哪条指示器都不留孤线,
           也不会出现两条线紧挨着。 -->
      <!-- 协同 agent:本对话有未销毁的协同 agent 时才出现(没有就不显示),
           数字是还在干活的个数;点开向上弹出面板,可看状态/往来、发消息、销毁。 -->
      <div v-if="(collabTotal ?? 0) > 0" class="relative flex items-center">
        <button
          ref="collabBtnEl"
          class="sb-btn cursor-pointer transition-colors hover:bg-hover-overlay hover:text-text"
          :class="collabPanelOpen ? 'bg-hover-overlay text-text' : ''"
          :title="collabTitle"
          aria-label="协同 agent"
          aria-haspopup="dialog"
          :aria-expanded="collabPanelOpen"
          @click="toggleCollabPanel"
        >
          <BotIcon :class="(collabLive ?? 0) > 0 ? 'text-status' : ''" />
          <span class="num mono sb-t sb-num">{{ collabLive ?? 0 }}</span>
          <span class="tracking-[0.02em] max-[760px]:hidden sb-t">协同</span>
          <!-- 主对话正卡在 agent_wait 上:打一个脉冲点,避免「界面安静但其实在等」 -->
          <span
            v-if="(collabWait || '').trim()"
            class="flex-none w-1.5 h-1.5 rounded-full bg-status animate-pulse sb-shape"
            aria-label="主对话正在等待协同 agent"
          ></span>
        </button>
        <CollabPanel
          v-if="collabPanelOpen"
          direction="up"
          :conv-id="convId || ''"
          :anchor="collabBtnEl"
          :on-close="() => (collabPanelOpen = false)"
        />
      </div>

      <span v-if="hasCollab && hasPlan" class="w-px h-[13px] bg-border flex-none mx-1" />

      <!-- 进度面板:工作区存在 plan.md 时才出现(收尾删文件即消失),只读展示,
           点开向上弹出清单。全部完成时图标转成功色。 -->
      <div v-if="plan" class="relative flex items-center">
        <button
          ref="planBtnEl"
          class="sb-btn cursor-pointer transition-colors hover:bg-hover-overlay hover:text-text"
          :class="planPanelOpen ? 'bg-hover-overlay text-text' : ''"
          :title="
            `进度 ${plan.done}/${plan.tasks.length}` + (plan.goal ? `\n目标:${plan.goal}` : '') + '\n点击查看清单'
          "
          aria-label="进度面板"
          aria-haspopup="dialog"
          :aria-expanded="planPanelOpen"
          @click="togglePlanPanel"
        >
          <ListIcon :class="planAllDone ? 'text-success' : ''" />
          <span class="tracking-[0.02em] max-[760px]:hidden sb-t">进度</span>
          <span class="num mono sb-t sb-num">{{ plan.done }}/{{ plan.tasks.length }}</span>
        </button>
        <PlanPanel v-if="planPanelOpen" :plan="plan" :anchor="planBtnEl" :on-close="() => (planPanelOpen = false)" />
      </div>

      <span v-if="hasBg && (hasCollab || hasPlan)" class="w-px h-[13px] bg-border flex-none mx-1" />

      <!-- 后台任务:本对话有任务时才出现(运行中的用主色 + 徽标),点开可结束长驻进程。
           面板向上弹(状态栏在最底部)。 -->
      <div v-if="(bgTasks?.length ?? 0) > 0" class="relative flex items-center">
        <button
          ref="bgBtnEl"
          class="sb-btn cursor-pointer transition-colors hover:bg-hover-overlay hover:text-text"
          :class="bgPanelOpen ? 'bg-hover-overlay text-text' : ''"
          :title="(bgRunningCount ?? 0) > 0 ? `后台任务:${bgRunningCount} 个运行中(点击管理)` : '后台任务:已全部退出(点击查看退出码)'"
          aria-label="后台任务"
          aria-haspopup="dialog"
          :aria-expanded="bgPanelOpen"
          @click="toggleBgPanel"
        >
          <RunIcon :class="(bgRunningCount ?? 0) > 0 ? 'text-success' : ''" />
          <span class="num mono sb-t sb-num">{{ bgRunningCount ?? 0 }}</span>
          <span class="tracking-[0.02em] max-[760px]:hidden sb-t">后台任务</span>
        </button>
        <BgTasksPanel
          v-if="bgPanelOpen"
          direction="up"
          :anchor="bgBtnEl"
          :tasks="bgTasks || []"
          :busy-id="bgBusyId || ''"
          :error="bgError || ''"
          :on-kill="(id: string) => onKillBgTask?.(id)"
          :on-close="() => (bgPanelOpen = false)"
        />
      </div>

      <span v-if="hasIndicators" class="w-px h-[13px] bg-border flex-none mx-1" />

      <!-- 消息数 -->
      <span
        class="sb-btn cursor-default"
        :title="hasConversation ? `当前对话共 ${messageCount} 条消息 · ${group}` : '尚未创建对话'"
      >
        <ChatBubbleIcon />
        <span class="num mono sb-t sb-num sb-num-msg">{{ messageCount }}</span>
        <span class="tracking-[0.02em] max-[760px]:hidden sb-t">消息</span>
      </span>

      <template v-if="pct !== null">
        <span class="w-px h-[13px] bg-border flex-none mx-1" />

        <!-- 上下文占用 + 阈值(三态:正常/接近阈值/超限) -->
        <span
          class="sb-btn cursor-default"
          :class="ctxState === 'over' ? 'text-error' : ctxState === 'warn' ? 'text-warning' : ''"
          :title="
            (ctxState === 'over'
              ? `上下文占用已达压缩阈值 ${Math.round(compressThreshold)}%,继续对话将自动压缩旧消息`
              : ctxState === 'warn'
                ? `上下文占用接近压缩阈值(当前 ${Math.round(pct)}% / 阈值 ${Math.round(compressThreshold)}%)`
                : `上下文占用 ${fmtTokens(lastIn)} / ${fmtTokens(limit)}(${Math.round(pct)}%)`) +
            (estimated ? `\n模型未收录于内置上下文表,窗口按默认 128K 估算——可在设置「模型」→ 模型列表里为该模型填写输入上下文` : '') +
            budgetDetail
          "
        >
          <ContextGaugeIcon />
          <span class="num mono sb-t sb-num" :class="ctxState === 'over' ? 'text-error' : ctxState === 'warn' ? 'text-warning' : ''">{{ Math.round(pct) }}%</span>
          <span class="relative w-16 h-1.5 rounded-full bg-progress-track flex-none overflow-hidden max-[760px]:w-11 max-[560px]:hidden sb-shape">
            <span
              class="absolute left-0 top-0 bottom-0 rounded-full transition-[width,background-color] duration-300"
              :class="ctxState === 'over' ? 'bg-error' : ctxState === 'warn' ? 'bg-warning' : 'bg-status ctx-bar-ok'"
              :style="{ width: `${Math.round(pct)}%` }"
            />
            <span class="absolute top-[-1px] bottom-[-1px] w-[1.5px] bg-tick z-[2] rounded-full" :style="{ left: `${triggerPct}%` }" />
          </span>
          <span class="underline decoration-dotted decoration-[var(--border)] underline-offset-2 sb-t sb-num">{{ Math.round(compressThreshold) }}%</span>
          <span
            class="w-1.5 h-1.5 rounded-full bg-error animate-[tpulse_1s_ease-in-out_infinite] sb-shape"
            :class="ctxState === 'over' ? 'block' : 'hidden'"
          />
        </span>
      </template>

      <template v-if="showTokens">
        <span class="w-px h-[13px] bg-border flex-none mx-1" />

        <!-- 缓存命中率(在总用量左侧):命中输入 token ÷ 累计输入 token -->
        <span
          v-if="cachePct !== null"
          class="sb-btn cursor-default"
          :title="
            `缓存命中率 ${Math.round(cachePct)}%` +
            (collabUsage ? '(含协同 agent)' : '') +
            `\n命中 ${fmtTokens(merged.cacheHitTokens)} / 输入 ${fmtTokens(merged.inputTokens)}` +
            (collabUsage
              ? `\n协同 agent:命中 ${fmtTokens(collabUsage.cacheHitTokens)} / 输入 ${fmtTokens(collabUsage.promptTokens)}`
              : '')
          "
        >
          <ContextIcon />
          <span class="num mono sb-t sb-num">{{ Math.round(cachePct) }}%</span>
          <span class="tracking-[0.02em] max-[760px]:hidden sb-t">缓存命中</span>
        </span>

        <span class="w-px h-[13px] bg-border flex-none mx-1 max-[560px]:hidden" />
        <!-- token 总消耗 -->
        <span
          class="sb-btn cursor-default"
          :title="
            `模型累计消耗 ${totalTokens.toLocaleString('en-US')} tokens` +
            (collabUsage ? '(含协同 agent)' : '') +
            `\n输入 ${used.toLocaleString('en-US')}` +
            (cachePct !== null
              ? `(缓存命中 ${Math.round(cachePct)}% / ${fmtTokens(merged.cacheHitTokens)})`
              : '') +
            ` · 输出 ${(merged.outputTokens || 0).toLocaleString('en-US')}` +
            (merged.thinkingTokens > 0 ? `(思考 ${fmtTokens(merged.thinkingTokens)})` : '') +
            (collabUsage
              ? `\n协同 agent:输入 ${collabUsage.promptTokens.toLocaleString('en-US')} · 输出 ${collabUsage.completionTokens.toLocaleString('en-US')}`
              : '')
          "
        >
          <TokenIcon />
          <span class="num mono sb-t sb-num">{{ fmtTokens(totalTokens) }}</span>
          <span class="tracking-[0.02em] max-[760px]:hidden sb-t">tokens</span>
        </span>
      </template>

      <!-- 压缩进度:进行中常驻显示实时秒数与段进度(面板关掉也看得见),
           刚结束保留 8 秒结果快照;点开看阶段明细并停止手动压缩 -->
      <span v-if="showRun" class="w-px h-[13px] bg-border flex-none mx-1" />
      <div v-if="showRun" class="relative flex items-center">
        <button
          ref="runBtnEl"
          class="h-[17px] px-2.5 rounded-full bg-status text-white text-[11px] font-semibold flex items-center gap-1 tracking-[0.02em] tabular-nums cursor-pointer"
          :class="runRunning ? '' : 'opacity-70'"
          :title="runTitle"
          aria-label="压缩进度"
          aria-haspopup="dialog"
          :aria-expanded="runPanelOpen"
          @click="runPanelOpen = !runPanelOpen"
        >
          <CompressIcon />
          <span>{{ runLabel }}</span>
        </button>
        <CompactProgress
          v-if="runPanelOpen && run"
          :run="run"
          :anchor="runBtnEl"
          :on-cancel="onCancelCompact"
          :on-close="() => (runPanelOpen = false)"
        />
      </div>

      <!-- 已达阈值但没在压缩:只提示会触发自动压缩。
           做成非按钮外观的胶囊:实心主色块在这条状态栏上的含义是「点得开」,
           同款实心但点不动会让人以为程序没反应。 -->
      <span
        v-if="!showRun && ctxState === 'over'"
        class="h-[17px] px-2.5 rounded-full border border-warning/60 text-warning text-[11px] font-semibold flex items-center gap-1 tracking-[0.02em] tabular-nums"
        title="上下文占用已达阈值,继续对话将自动压缩旧消息"
      >
        <CompressIcon />
        压缩上下文
      </span>
    </div>
  </footer>
</template>
