/**
 * 协同 agent 面板(状态栏「协同」入口)。
 *
 * 协同 agent 是主对话派出去、独立跑在后台的「另一条对话」:它们有自己的上下文,
 * 与主对话共享工作区与模型,靠信箱互相收发消息(异步,不需要谁等谁)。
 *
 * 用户对这块的要求很明确:不能是黑箱,但也不要一堆要点开才知道的东西。所以每张卡片
 * 顶部就是五件事,一行一件(收起态全部可见):
 *   1. 它是干什么的 —— 派单任务一句话(单行,溢出省略;全文在「任务」页);
 *   2. 此刻在干什么 —— 当前活动行(运行中转圈);
 *   3. 上一次输出的正文 —— 单行,溢出省略(运行中显示正在写的正文尾部);
 *   4. 工具调用 —— 只列最近几个工具的中文名 + 累计次数,不给详情、点了也没反应
 *      (要看参数与结果去「过程」页);
 *   5. 跑了多久 / 烧了多少 token / 最近一次活动时间(模型与主对话一致,不显示);
 * 展开后才是四页明细:过程(完整日志,新的在最上) / 往来(信箱消息) / 输出(各轮正文) / 任务。
 * 还能以用户身份给它发消息(等于 agent_send)、让它重试、销毁它。
 *
 * 入口在状态栏(见 StatusBar.vue),所以面板自下向上弹;位置由 useViewportPanel 按
 * 「按钮矩形 + 视口尺寸」算(fixed),窗口变窄时收窄并夹在视口内
 * ——不能写死 absolute:那个按钮不在窗口右端,窗口一窄面板就会被裁到窗口外。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import type { WailsCollabAgent, WailsCollabLogLine, WailsCollabWait } from '../wails.d';
import { useViewportPanel } from '../composables/useViewportPanel';
import { RefreshIcon, SendIcon, TrashIcon } from './icons';
import { toolLabel } from '../utils/toolNames';

const props = defineProps<{
  /** 主对话 id(协同 agent 都属于它) */
  convId: string;
  /** 定位基准:状态栏的协同按钮(面板挂在它上方) */
  anchor?: HTMLElement | null;
  /** 弹出方向:up = 状态栏(默认)/ down = 顶栏风格入口 */
  direction?: 'up' | 'down';
  onClose: () => void;
}>();

const { style: panelStyle } = useViewportPanel({
  anchor: computed(() => props.anchor),
  width: 560,
  maxHeight: 660,
  direction: props.direction || 'up',
});

/**
 * 主对话此刻是否正卡在 agent_wait 上(阻塞等待某个协同 agent 的事件)。
 * 主 agent 在等的时候界面上不能一片安静 —— 那又变成黑箱了。
 */
const wait = ref<WailsCollabWait | null>(null);
const agents = ref<WailsCollabAgent[]>([]);
const notice = ref('');
/** 卡片展开状态(默认展开正在干的那些) */
const openOf = reactive<Record<string, boolean>>({});
/** 展开后的当前页 */
const tabOf = reactive<Record<string, 'log' | 'mail' | 'out' | 'task'>>({});
/** 正在输入的 agent id → 草稿 */
const drafts = reactive<Record<string, string>>({});
/** 当前时刻(每秒跳一次:运行中的「已跑 Ns」要实时走) */
const now = ref(Date.now());

const STATUS_TEXT: Record<string, string> = {
  running: '运行中',
  idle: '待命',
  done: '已完成',
  stopped: '已销毁',
  error: '出错',
};
const statusText = (s: string): string => STATUS_TEXT[s] || s;

/** 状态点/胶囊配色:运行中走状态色,出错走危险色,已完成走成功色,其余次要 */
const statusClass = (s: string): string => {
  switch (s) {
    case 'running':
      return 'text-status border-status/40 bg-status/10';
    case 'error':
      return 'text-danger border-danger/40 bg-danger/10';
    case 'done':
      return 'text-success border-success/40 bg-success/10';
    default:
      return 'text-text-secondary border-border bg-transparent';
  }
};

const liveCount = computed(() => agents.value.filter((a) => a.status === 'running' || a.status === 'idle').length);

/* ---------------- 数据同步 ---------------- */

let timer: number | null = null;
let tick: number | null = null;
let lastRefresh = 0;
/** 请求序号:只应用最新一次快照(异步乱序时旧快照会盖掉新值) */
let reqSeq = 0;

const refresh = async (force = false) => {
  const at = Date.now();
  if (!force && at - lastRefresh < 500) return;
  lastRefresh = at;
  const api = window.go?.main?.App;
  if (!props.convId || !api?.CollabList) {
    agents.value = [];
    wait.value = null;
    return;
  }
  const seq = ++reqSeq;
  try {
    const r = await api.CollabList(props.convId);
    if (seq !== reqSeq) return;
    if (r.error) notice.value = r.error;
    agents.value = r.agents || [];
    wait.value = r.wait || null;
    // 卡片收起态已经把「干什么 / 在干什么 / 上次输出 / 工具 / 用量」全摆在明面上,
    // 不再自动展开某一页把版面撑长;要看明细用户自己点。
  } catch (e) {
    notice.value = String(e);
  }
};

/* ---------------- 操作 ---------------- */

const send = async (a: WailsCollabAgent) => {
  const text = (drafts[a.id] || '').trim();
  const api = window.go?.main?.App;
  if (!text || !api?.CollabSendUser) return;
  const err = await api.CollabSendUser(props.convId, a.id, text);
  notice.value = err || '';
  if (!err) drafts[a.id] = '';
  void refresh(true);
};

/** 可以「重试」的状态:跑失败或半途停下(保留上下文接着干,不必销毁重派) */
const canRetry = (a: WailsCollabAgent): boolean => a.status === 'error' || a.status === 'idle';

/** 按钮文案:失败叫「重试」,只是停下等新的叫「继续」 */
const retryLabel = (a: WailsCollabAgent): string => (a.status === 'error' ? '重试' : '继续');

const retry = async (a: WailsCollabAgent) => {
  const api = window.go?.main?.App;
  if (!api?.CollabRetryAgent) return;
  const err = await api.CollabRetryAgent(props.convId, a.id);
  notice.value = err || '';
  void refresh(true);
};

const stopAgent = async (a: WailsCollabAgent) => {  const api = window.go?.main?.App;
  if (!api?.CollabStopAgent) return;
  const err = await api.CollabStopAgent(props.convId, a.id);
  if (err) notice.value = err;
  void refresh(true);
};

const toggle = (a: WailsCollabAgent, tab?: 'log' | 'mail' | 'out' | 'task') => {
  if (tab) {
    openOf[a.id] = true;
    tabOf[a.id] = tab;
    return;
  }
  openOf[a.id] = !openOf[a.id];
  if (openOf[a.id] && !tabOf[a.id]) tabOf[a.id] = 'log';
};

/* ---------------- 展示辅助 ---------------- */

const fmtDur = (ms: number): string => {
  if (!ms || ms <= 0) return '0s';
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m${String(s % 60).padStart(2, '0')}s`;
  return `${Math.floor(m / 60)}h${String(m % 60).padStart(2, '0')}m`;
};

const fmtTokens = (n: number): string => (n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n));

const fmtTime = (ms: number): string => {
  if (!ms) return '';
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
};

/** 运行中已经跑了多久(每秒跳) */
const runElapsed = (a: WailsCollabAgent): number => (a.runStartedAt > 0 ? Math.max(0, now.value - a.runStartedAt) : 0);

/** 多行文本的第一行非空内容(卡片上每项只占一行,溢出交给 truncate 省略) */
const firstLineOf = (s: string | undefined): string => {
  for (const line of String(s || '').split('\n')) {
    const t = line.trim();
    if (t) return t;
  }
  return '';
};

/** 它是干什么的:派单任务的第一行(全文在「任务」页) */
const taskBrief = (a: WailsCollabAgent): string => firstLineOf(a.task) || '—';

/**
 * 上一次输出的正文(单行):运行中显示正在写的正文尾部(后端 400ms 节流推送),
 * 否则显示最近一轮的完整正文。全文都在「输出」页。
 */
const outputBrief = (a: WailsCollabAgent): string => {
  const line = firstLineOf(a.runStartedAt > 0 && a.live ? a.live : a.lastReply);
  if (line) return line;
  return a.status === 'running' ? '还没写出正文' : '还没有输出';
};

/** 输出的完整正文(给 title 用:鼠标悬停能看到全文,不必展开) */
const outputTip = (a: WailsCollabAgent): string =>
  (a.runStartedAt > 0 && a.live ? a.live : a.lastReply || '').trim();

/**
 * 本轮调过的工具名(最近 5 个,中文名,用顿号连):用户只想看「它在用什么工具」,
 * 参数与结果一律不给 —— 那一行的点击不做任何响应。
 */
const toolNames = (a: WailsCollabAgent): string => {
  const all = a.recentTools || [];
  if (!all.length) return '';
  const shown = all.slice(-5).map((t) => toolLabel(t));
  return (all.length > shown.length ? '… ' : '') + shown.join('、');
};

/** 活动行的着色:出错红、其余次要(运行中用转圈点提示) */
const activityClass = (s: string): string => (s === 'error' ? 'text-danger' : 'text-text');

/** 过程日志:新的在最上边(与压缩过程日志同一口径) */
const logRows = (a: WailsCollabAgent): WailsCollabLogLine[] => [...(a.log || [])].reverse();

/** 日志行的着色:工具/结果/来信/出错各有颜色,其余次要 */
const logClass = (kind: string): string => {
  switch (kind) {
    case 'tool':
      return 'text-status';
    case 'result':
      return 'text-text';
    case 'msg':
      return 'text-success';
    case 'err':
      return 'text-danger';
    case 'done':
    case 'start':
      return 'text-text';
    default:
      return 'text-text-secondary';
  }
};

/** 各轮正文(输出页):assistant 历史就是每轮结论 */
const replies = (a: WailsCollabAgent): string[] => {
  const out = (a.turns || []).filter((t) => t.role === 'assistant' && t.text.trim()).map((t) => t.text);
  if (!out.length && a.lastReply) out.push(a.lastReply);
  return out;
};

/** 消息往来的发送方显示名 */
const senderName = (from: string): string => {
  if (from === 'main') return '主对话';
  const hit = agents.value.find((a) => a.id === from);
  return hit ? hit.name : from;
};

const KIND_LABEL: Record<string, string> = {
  task: '派单',
  guide: '引导',
  answer: '回答',
  ask: '提问',
  report: '上报',
  note: '互递',
};
const kindLabel = (k: string): string => KIND_LABEL[k] || k;

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};

let unsub: (() => void) | null = null;
onMounted(() => {
  window.addEventListener('keydown', onKey);
  void refresh(true);
  // 后端每次状态/日志/正文变化都推这个 topic(见 collab_run.go 的 Emit)。
  // 事件只当「该刷新了」的信号:快照里的日志才是权威(事件行不本地累加,
  // 否则快照替换时会重复)。live 事件例外 —— 它每 400ms 一次,只能即时写。
  unsub = window.runtime?.EventsOn?.('collab:progress', (ev: any) => {
    if (!ev || (ev.convId && ev.convId !== props.convId)) return;
    if (ev.kind === 'live' && ev.agentId) {
      const hit = agents.value.find((a) => a.id === ev.agentId);
      if (hit) hit.live = ev.text || '';
      return;
    }
    /* 等待状态自带快照:直接应用,不重拉 —— 拉快照是异步的,等待开始与结束
     * 紧挨着时先发起的请求可能后返回,用旧值覆盖掉新值(等待行会一直挂着) */
    if (ev.kind === 'wait') {
      wait.value = ev.wait || null;
      return;
    }
    void refresh();
  }) || null;
  // 运行中的轮次可能长时间不产生事件(模型思考中):每秒兜一次,保证状态不僵住
  timer = window.setInterval(() => void refresh(), 2000);
  tick = window.setInterval(() => (now.value = Date.now()), 1000);
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey);
  if (unsub) unsub();
  if (timer !== null) window.clearInterval(timer);
  if (tick !== null) window.clearInterval(tick);
});
</script>

<template>
  <div class="fixed inset-0 z-30" v-dismiss="onClose" />
  <div
    class="fixed z-40 flex flex-col bg-bg border border-border rounded-card shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
    :style="panelStyle"
    role="dialog"
    aria-label="协同 agent"
  >
    <div class="flex-none flex items-center gap-2 px-3 py-2 border-b border-border">
      <span class="text-xs font-semibold">协同 agent</span>
      <span class="num mono text-[11px] text-text-secondary">{{ liveCount }}/{{ agents.length }}</span>
      <div class="flex-1"></div>
      <button
        class="w-6 h-6 rounded-ctrl flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="刷新"
        aria-label="刷新协同列表"
        @click="void refresh(true)"
      >
        <RefreshIcon />
      </button>
      <button
        class="w-6 h-6 rounded-ctrl flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="关闭"
        aria-label="关闭协同面板"
        @click="onClose"
      >
        ✕
      </button>
    </div>

    <div v-if="notice" class="flex-none px-3 py-1.5 text-[11px] text-danger bg-[rgba(255,0,0,0.08)] break-words">
      {{ notice }}
    </div>

    <!-- 主对话正在等待:agent_wait 把它卡在这里,界面上必须有这一行 -->
    <div
      v-if="wait"
      class="flex-none flex items-center gap-2 px-3 py-1.5 border-b border-border bg-hover-overlay"
      aria-live="polite"
    >
      <span class="flex-none w-1.5 h-1.5 rounded-full bg-status animate-pulse"></span>
      <span class="flex-1 min-w-0 text-[11px] text-text truncate" :title="wait.summary">
        主对话正在{{ wait.summary }}
      </span>
      <span class="flex-none num mono text-[10px] text-text-secondary">已等 {{ fmtDur(now - wait.since) }}</span>
    </div>

    <div class="flex-1 min-h-0 overflow-y-auto p-1.5 scroll">
      <div v-if="agents.length === 0" class="px-3 py-8 text-center text-[13px] text-text-secondary leading-6">
        还没有协同 agent<br />
        <span class="text-[11px] opacity-70">
          在对话里让模型把一件独立的事派出去(它会调用 agent_spawn),这里就会出现它
        </span>
      </div>

      <div v-for="a in agents" :key="a.id" class="mb-1.5 rounded-card border border-border/70 overflow-hidden">
        <!-- 头部:名字 · 状态 · 轮次 · 重试/销毁(点整行展开明细) -->
        <div
          class="flex items-center gap-2 px-2 pt-1.5 cursor-pointer hover:bg-hover-overlay"
          role="button"
          :aria-expanded="!!openOf[a.id]"
          @click="toggle(a)"
        >
          <span class="flex-none text-text-secondary text-[10px]">{{ openOf[a.id] ? '▾' : '▸' }}</span>
          <span class="text-xs text-text font-medium truncate max-w-[34%]" :title="a.name">{{ a.name }}</span>
          <span class="flex-none text-[10px] leading-4 px-1.5 rounded border" :class="statusClass(a.status)">
            {{ statusText(a.status) }}
          </span>
          <span class="flex-none num mono text-[10px] text-text-secondary">第 {{ a.rounds }} 轮</span>
          <div class="flex-1"></div>
          <button
            v-if="canRetry(a)"
            class="flex-none h-6 px-1.5 rounded-ctrl flex items-center gap-1 text-[10px] text-text-secondary hover:bg-hover-overlay hover:text-status"
            title="从上次中断处继续(保留上下文与已完成的产出,不必销毁重派)"
            aria-label="重试该协同 agent"
            @click.stop="void retry(a)"
          >
            <RefreshIcon />{{ retryLabel(a) }}
          </button>
          <button
            v-if="a.status !== 'stopped'"
            class="flex-none w-6 h-6 rounded-ctrl flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-danger"
            title="销毁该协同 agent"
            aria-label="销毁该协同 agent"
            @click.stop="void stopAgent(a)"
          >
            <TrashIcon />
          </button>
        </div>

        <!-- 它是干什么的:派单任务一行(全文见「任务」页) -->
        <div class="px-2 pt-1 flex items-baseline gap-1.5 text-[11px]">
          <span class="flex-none text-text-secondary">任务</span>
          <span class="flex-1 min-w-0 truncate text-text" :title="a.task">{{ taskBrief(a) }}</span>
        </div>

        <!-- 此刻在干什么(运行中带脉冲点) -->
        <div class="px-2 pt-0.5 flex items-center gap-1.5 text-[11px]">
          <span v-if="a.status === 'running'" class="flex-none w-1.5 h-1.5 rounded-full bg-status animate-pulse"></span>
          <span class="flex-none text-text-secondary">正在</span>
          <span class="flex-1 min-w-0 truncate" :class="activityClass(a.status)" :title="a.lastLine">
            {{ a.lastLine || '—' }}
          </span>
        </div>

        <!-- 上一次输出的正文:单行,溢出省略(全文见「输出」页) -->
        <div class="px-2 pt-0.5 flex items-baseline gap-1.5 text-[11px]">
          <span class="flex-none text-text-secondary">输出</span>
          <span class="flex-1 min-w-0 truncate text-text" :title="outputTip(a)">{{ outputBrief(a) }}</span>
        </div>

        <!-- 工具调用:只给名字与次数,不给详情、点了也不响应(要细节去「过程」页) -->
        <div class="px-2 pt-1 flex items-center gap-1.5 text-[10px] text-text-secondary select-none">
          <span v-if="a.status === 'running'" class="flex-none proc-spin" aria-hidden="true"></span>
          <span class="flex-1 min-w-0 truncate">{{ toolNames(a) || (a.status === 'running' ? '还没调用工具' : '没调用工具') }}</span>
          <span class="flex-none num mono">{{ a.toolCalls }} 个工具调用</span>
        </div>

        <!-- 元信息:跑了多久 · 烧了多少 token · 最近一次活动(模型与主对话一致,不显示) -->
        <div class="px-2 pt-0.5 pb-1 flex items-center gap-2 flex-wrap text-[10px] text-text-secondary num mono">
          <span v-if="a.runStartedAt > 0" class="text-status">已跑 {{ fmtDur(runElapsed(a)) }}</span>
          <span v-else-if="a.elapsedMs > 0">累计 {{ fmtDur(a.elapsedMs) }}</span>
          <span>↑{{ fmtTokens(a.usage.promptTokens) }} ↓{{ fmtTokens(a.usage.completionTokens) }}</span>
          <span class="ml-auto opacity-70">{{ fmtTime(a.updatedAt) }}</span>
        </div>

        <!-- 页签:过程 / 往来 / 输出 / 任务 -->
        <div class="px-2 pb-1 flex items-center gap-1">
          <button
            class="text-[11px] px-1.5 py-0.5 rounded-ctrl hover:bg-hover-overlay"
            :class="openOf[a.id] && (tabOf[a.id] || 'log') === 'log' ? 'text-text bg-hover-overlay' : 'text-text-secondary'"
            @click.stop="toggle(a, 'log')"
          >过程 {{ (a.log || []).length }}</button>
          <button
            class="text-[11px] px-1.5 py-0.5 rounded-ctrl hover:bg-hover-overlay"
            :class="openOf[a.id] && tabOf[a.id] === 'mail' ? 'text-text bg-hover-overlay' : 'text-text-secondary'"
            @click.stop="toggle(a, 'mail')"
          >往来 {{ a.messages.length }}</button>
          <button
            class="text-[11px] px-1.5 py-0.5 rounded-ctrl hover:bg-hover-overlay"
            :class="openOf[a.id] && tabOf[a.id] === 'out' ? 'text-text bg-hover-overlay' : 'text-text-secondary'"
            @click.stop="toggle(a, 'out')"
          >输出 {{ replies(a).length }}</button>
          <button
            class="text-[11px] px-1.5 py-0.5 rounded-ctrl hover:bg-hover-overlay"
            :class="openOf[a.id] && tabOf[a.id] === 'task' ? 'text-text bg-hover-overlay' : 'text-text-secondary'"
            @click.stop="toggle(a, 'task')"
          >任务</button>
        </div>

        <!-- 展开区:四页内容 -->
        <div v-if="openOf[a.id]" class="mx-2 mb-1.5 rounded-ctrl border border-border overflow-hidden">
          <!-- 过程:完整日志,新的在最上边 -->
          <div v-if="(tabOf[a.id] || 'log') === 'log'" class="max-h-[240px] overflow-y-auto scroll p-1.5">
            <div
              v-for="(l, i) in logRows(a)"
              :key="`${l.at}-${i}`"
              class="flex gap-1.5 text-[11px] leading-4 py-[1px]"
            >
              <span class="flex-none num mono text-[10px] text-text-secondary/70">{{ fmtTime(l.at) }}</span>
              <span class="flex-1 min-w-0 break-words whitespace-pre-wrap" :class="logClass(l.kind)">{{ l.text }}</span>
            </div>
            <div v-if="!(a.log || []).length" class="px-1 py-2 text-[11px] text-text-secondary">
              还没有过程记录(它一开跑,每次请求、每个工具调用都会落在这里)
            </div>
          </div>

          <!-- 往来:信箱消息 -->
          <div v-else-if="tabOf[a.id] === 'mail'" class="max-h-[240px] overflow-y-auto scroll">
            <div v-for="m in a.messages" :key="m.id" class="px-2 py-1 border-b border-border/60 last:border-b-0">
              <div class="flex items-baseline gap-1.5 text-[10px] text-text-secondary">
                <span class="font-medium">{{ senderName(m.from) }}</span>
                <span>· {{ kindLabel(m.kind) }}</span>
                <span class="num mono opacity-60">{{ fmtTime(m.at) }}</span>
              </div>
              <div class="text-[11px] text-text break-words whitespace-pre-wrap">{{ m.text }}</div>
            </div>
            <div v-if="a.messages.length === 0" class="px-2 py-2 text-[11px] text-text-secondary">还没有往来消息</div>
          </div>

          <!-- 输出:各轮正文全文(最新的在最上) -->
          <div v-else-if="tabOf[a.id] === 'out'" class="max-h-[240px] overflow-y-auto scroll p-2">
            <div v-for="(r, i) in [...replies(a)].reverse()" :key="i" class="mb-2 last:mb-0">
              <div class="text-[10px] text-text-secondary mb-0.5">
                第 {{ replies(a).length - i }} 段输出 · {{ r.length }} 字
              </div>
              <div class="text-[11px] text-text leading-4 break-words whitespace-pre-wrap">{{ r }}</div>
            </div>
            <div v-if="!replies(a).length" class="text-[11px] text-text-secondary">
              它还没产出正文(运行中会先显示在上面的「正在输出」里)
            </div>
          </div>

          <!-- 任务:派单原话 -->
          <div v-else class="max-h-[240px] overflow-y-auto scroll p-2">
            <div class="text-[10px] text-text-secondary mb-0.5">
              派单于 {{ fmtTime(a.createdAt) }}
            </div>
            <div class="text-[11px] text-text leading-4 break-words whitespace-pre-wrap">{{ a.task }}</div>
          </div>
        </div>

        <!-- 以用户身份发消息(它就是 agent_send 的入口) -->
        <div v-if="a.status !== 'stopped' && a.status !== 'done'" class="px-2 pb-2 flex items-center gap-1.5">
          <input
            v-model="drafts[a.id]"
            class="flex-1 min-w-0 h-7 px-2 text-[11px] bg-input border border-border rounded-ctrl text-text outline-none focus:border-status"
            :placeholder="a.status === 'running' ? '插话(它下一轮就会看到)' : '发消息并唤起它'"
            @keydown.enter.prevent="void send(a)"
          />
          <button
            class="flex-none w-7 h-7 rounded-ctrl flex items-center justify-center bg-status text-white disabled:opacity-40"
            :disabled="!(drafts[a.id] || '').trim()"
            title="发送"
            aria-label="发送消息"
            @click="void send(a)"
          >
            <SendIcon />
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
