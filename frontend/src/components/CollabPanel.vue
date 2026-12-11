/**
 * 协同 agent 面板(状态栏「协同」入口)。
 *
 * 协同 agent 是主对话派出去、独立跑在后台的「另一条对话」:它们有自己的上下文,
 * 与主对话共享工作区与模型,靠信箱互相收发消息(异步,不需要谁等谁)。
 * 面板负责四件事,都只读/发消息,不替模型做决策:
 *   - 看每个协同 agent 的状态(运行中/待命/已完成/已销毁/出错)与最近活动;
 *   - 展开它和主对话的消息往来(谁问了什么、谁答了什么);
 *   - 以用户身份给它发消息(等于 agent_send,它没在跑就顺手唤起);
 *   - 销毁不需要的 agent。
 *
 * 入口在状态栏(见 StatusBar.vue),所以面板自下向上弹;位置由 useViewportPanel 按
 * 「按钮矩形 + 视口尺寸」算(fixed),窗口变窄时收窄并夹在视口内
 * ——不能写死 absolute:那个按钮不在窗口右端,窗口一窄面板就会被裁到窗口外。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import type { WailsCollabAgent } from '../wails.d';
import { useViewportPanel } from '../composables/useViewportPanel';
import { RefreshIcon, SendIcon, TrashIcon } from './icons';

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
  width: 420,
  maxHeight: 560,
  direction: props.direction || 'up',
});

const agents = ref<WailsCollabAgent[]>([]);
const loading = ref(false);
const notice = ref('');
/** 展开消息往来的 agent id */
const expanded = reactive<Record<string, boolean>>({});
/** 正在输入的 agent id → 草稿 */
const drafts = reactive<Record<string, string>>({});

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

let timer: number | null = null;
let lastRefresh = 0;

/** 拉一次快照(节流:运行中的活动行变化很频繁,300ms 内只拉一次) */
const refresh = async (force = false) => {
  const now = Date.now();
  if (!force && now - lastRefresh < 300) return;
  lastRefresh = now;
  const api = window.go?.main?.App;
  if (!props.convId || !api?.CollabList) {
    agents.value = [];
    return;
  }
  loading.value = true;
  try {
    const r = await api.CollabList(props.convId);
    if (r.error) notice.value = r.error;
    agents.value = r.agents || [];
  } catch (e) {
    notice.value = String(e);
  } finally {
    loading.value = false;
  }
};

const send = async (a: WailsCollabAgent) => {
  const text = (drafts[a.id] || '').trim();
  const api = window.go?.main?.App;
  if (!text || !api?.CollabSendUser) return;
  const err = await api.CollabSendUser(props.convId, a.id, text);
  notice.value = err || '';
  if (!err) drafts[a.id] = '';
  void refresh(true);
};

const stopAgent = async (a: WailsCollabAgent) => {
  const api = window.go?.main?.App;
  if (!api?.CollabStopAgent) return;
  const err = await api.CollabStopAgent(props.convId, a.id);
  if (err) notice.value = err;
  void refresh(true);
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
  answer_: '回答',
  ask: '提问',
  report: '上报',
  note: '互递',
};
const kindLabel = (k: string): string => KIND_LABEL[k] || k;

const fmtTime = (ms: number): string => {
  if (!ms) return '';
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
};

/* Esc 关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};

let unsub: (() => void) | null = null;
onMounted(() => {
  window.addEventListener('keydown', onKey);
  void refresh(true);
  // 后端每次状态/活动变化都会推这个 topic(见 collab_run.go),这里只负责节流刷新
  unsub = window.runtime?.EventsOn?.('collab:progress', () => void refresh()) || null;
  // 运行中的轮次可能长时间不产生事件(模型思考中):每秒兜一次,保证状态不僵住
  timer = window.setInterval(() => void refresh(), 2000);
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey);
  if (unsub) unsub();
  if (timer !== null) window.clearInterval(timer);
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

    <div class="flex-1 min-h-0 overflow-y-auto p-1.5 scroll">
      <div v-if="agents.length === 0" class="px-3 py-8 text-center text-[13px] text-text-secondary leading-6">
        还没有协同 agent<br />
        <span class="text-[11px] opacity-70">
          在对话里让模型把一件独立的事派出去(它会调用 agent_spawn),这里就会出现它
        </span>
      </div>

      <div v-for="a in agents" :key="a.id" class="mb-1 rounded-ctrl">
        <div class="flex items-center gap-2 px-2 py-1.5 rounded-ctrl hover:bg-hover-overlay">
          <span class="text-xs text-text font-medium truncate max-w-[38%]" :title="a.name">{{ a.name }}</span>
          <span class="flex-none text-[10px] leading-4 px-1.5 rounded border" :class="statusClass(a.status)">
            {{ statusText(a.status) }}
          </span>
          <span class="flex-none num mono text-[10px] text-text-secondary">第 {{ a.rounds }} 轮</span>
          <div class="flex-1"></div>
          <button
            class="flex-none text-[11px] px-1.5 py-0.5 rounded-ctrl text-text-secondary hover:bg-hover-overlay hover:text-text"
            :title="expanded[a.id] ? '收起消息往来' : '看消息往来'"
            @click="expanded[a.id] = !expanded[a.id]"
          >
            {{ expanded[a.id] ? '收起' : `往来 ${a.messages.length}` }}
          </button>
          <button
            v-if="a.status !== 'stopped'"
            class="flex-none w-6 h-6 rounded-ctrl flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-danger"
            title="销毁该协同 agent"
            aria-label="销毁该协同 agent"
            @click="void stopAgent(a)"
          >
            <TrashIcon />
          </button>
        </div>

        <!-- 最近活动:一眼看出它此刻在干什么 -->
        <div v-if="a.lastLine" class="px-2 pb-1 text-[11px] text-text-secondary truncate" :title="a.lastLine">
          {{ a.lastLine }}
        </div>

        <!-- 派单原话(收起时只显示一行,展开往来时完整显示) -->
        <div v-if="!expanded[a.id]" class="px-2 pb-1.5 text-[11px] text-text-secondary/80 break-words line-clamp-2">
          {{ a.task }}
        </div>

        <div v-if="expanded[a.id]" class="mx-2 mb-1.5 rounded-ctrl border border-border overflow-hidden">
          <div class="px-2 py-1 text-[11px] text-text-secondary bg-hover-overlay break-words">任务:{{ a.task }}</div>
          <div class="max-h-[220px] overflow-y-auto scroll">
            <div v-for="m in a.messages" :key="m.id" class="px-2 py-1 border-t border-border/60">
              <div class="flex items-baseline gap-1.5 text-[10px] text-text-secondary">
                <span class="font-medium text-text-secondary">{{ senderName(m.from) }}</span>
                <span>· {{ kindLabel(m.kind) }}</span>
                <span class="num mono opacity-60">{{ fmtTime(m.at) }}</span>
              </div>
              <div class="text-[11px] text-text break-words whitespace-pre-wrap">{{ m.text }}</div>
            </div>
            <div v-if="a.messages.length === 0" class="px-2 py-2 text-[11px] text-text-secondary">还没有往来消息</div>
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
