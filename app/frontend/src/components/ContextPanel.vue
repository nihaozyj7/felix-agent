/**
 * 常驻上下文弹层(顶栏「上下文」按钮):编辑 AGENTS.md / MEMORY.md / 全局记忆。
 *
 * 三份文件都是每轮无条件注入 system prompt 常驻前缀的资产——AGENTS.md 是项目规范
 * (常驻指令),另外两份是记忆。平时由模型侧的 memory 工具与写工具维护;本层给用户
 * 一个直接改同一份文件的门:保存后下一轮对话即生效(宿主每轮重新读盘组装
 * system prompt),不必重启对话或重新加载工作区。
 * 三个 tab 各自保留未保存的草稿,来回切换不丢。
 * 经 Portal 挂到 body:消息列表的 content-visibility 会改变 fixed 的参照系。
 */
<script setup lang="ts">
import { RevealButton, TextEditor } from '../fileViewer';
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import Portal from './Portal.vue';
import FelixScene from './FelixScene.vue';
import CompactLog from './CompactLog.vue';
import { CloseIcon } from './icons';
import type { CompactRunState } from '../types';
import type { WailsCompactRecord, WailsContextInspect, WailsContextInspectDetail, WailsMemoryFile, WailsMemorySnapshot } from '../wails.d';
// token 展示走全局唯一口径(K / M / B,与状态栏等处一致)
import { fmtTokens } from '../utils/context';
import { errText } from '../utils/format';
import { COMPACT_PHASE_LABELS, compactRunSeconds } from '../utils/compact';
import { formatDuration } from '../utils/duration';

const props = defineProps<{
  convId: string;
  /** 当前对话是否已有工作区:没有工作区时项目规范 / 工作区记忆 / 上下文都不成立,
   *  面板只剩「全局记忆」(不是显示一份空编辑器让用户对着空白发呆) */
  hasWorkspace?: boolean;
  onClose: () => void;
  /** 手动压缩上下文:交给压缩子 agent,返回摘要与覆盖条数 */
  onCompress?: (quality: 'quality' | 'max') => Promise<{ summary: string; coveredCount: number }>;
  /** 查看当前上下文构成(只读) */
  onInspect?: () => Promise<WailsContextInspect>;
  /** 取构成清单某一项的全文(点开详情) */
  onInspectDetail?: (index: number) => Promise<WailsContextInspectDetail>;
  /** 最近的压缩记录(新的在前):压前压后、方式、耗时 */
  onHistory?: () => Promise<WailsCompactRecord[]>;
  /** 当前对话的压缩运行态(App 层维护):运行中时本面板换成压缩过程视图,
   *  关闭面板也要据此确认 */
  compactRun?: CompactRunState | null;
  /** 停止当前对话的手动压缩 */
  onCancelCompact?: () => void;
}>();

type Scope = 'agents' | 'project' | 'global';
type TabKey = Scope | 'compact';

const fileTabs: { scope: Scope; label: string; hint: string }[] = [
  { scope: 'agents', label: '项目规范', hint: 'AGENTS.md:本工作区的开发约定与命令,每轮注入' },
  { scope: 'project', label: '工作区记忆', hint: 'MEMORY.md:本工作区的事实与教训,由 memory 工具维护' },
  { scope: 'global', label: '全局记忆', hint: 'global_memory.md:所有对话共享' },
];

/* 「上下文」不是一份文件,而是这个对话的用量与构成——它不需要草稿与保存,
 * 所以单独成 tab、单独渲染(见模板里的 v-if),不进 drafts。 */
const tabs: { scope: TabKey; label: string; hint: string }[] = [
  ...fileTabs,
  { scope: 'compact', label: '上下文', hint: '当前上下文占用了多少、都由什么组成,以及手动压缩' },
];

/* 只显示「成立」的标签页:没有工作区就只剩全局记忆;某份文件还不存在时也没有可看的内容
 * (AGENTS.md 由 /初始化 生成、MEMORY.md 由 memory 工具维护,面板不是它们的唯一入口)。
 * 一条都不显示会让弹层变成空壳,所以全局记忆永远在。 */
const visibleTabs = computed(() =>
  tabs.filter((t) => {
    if (t.scope === 'global') return true;
    if (!props.hasWorkspace) return false;
    if (t.scope === 'compact') return true;
    const f = snap.value?.[t.scope as Scope];
    return !!f && f.exists && f.content.trim() !== '';
  }),
);

const snap = ref<WailsMemorySnapshot | null>(null);
/** 首次读盘是否已结束:标签页是按文件是否存在动态筛的,读盘前不做选中项纠正,
 *  否则会先落到「上下文」再跳回「项目规范」(开机就闪一下) */
const loaded = ref(false);
const drafts = reactive<Record<Scope, string>>({ agents: '', project: '', global: '' });
const active = ref<TabKey>('agents');
const saving = ref(false);
const loadError = ref('');
const error = ref('');
const hint = ref('');

/** 当前 tab 对应的草稿键(「压缩」tab 不是文件,返回 null) */
const scopeKey = computed<Scope | null>(() =>
  active.value === 'compact' ? null : (active.value as Scope),
);

/** 编辑器里的「当前 tab」换成更短的局部变量,模板里少写几层。
 *  「压缩」tab 没有草稿(不是一份文件),读写都退化成空串/无操作。 */
const draft = computed({
  get: () => {
    const k = scopeKey.value;
    return k ? drafts[k] : '';
  },
  set: (v: string) => {
    const k = scopeKey.value;
    if (k) drafts[k] = v;
  },
});

/** 当前 tab 对应的文件快照(路径/预算/已保存内容) */
const current = computed<WailsMemoryFile | null>(() =>
  snap.value && active.value !== 'compact' ? snap.value[active.value] : null,
);

/** 该 tab 是否有未保存改动(「压缩」tab 没有草稿) */
const tabDirty = (key: TabKey): boolean => {
  if (key === 'compact' || !snap.value) return false;
  return drafts[key] !== snap.value[key].content;
};

/** 当前草稿字节数:与后端同一口径(UTF-8 字节),预算按字节算 */
const used = computed(() => {
  const k = scopeKey.value;
  return k ? new TextEncoder().encode(drafts[k]).length : 0;
});
const budget = computed(() => current.value?.budget ?? 0);
const overBudget = computed(() => budget.value > 0 && used.value > budget.value);
const dirty = computed(() => {
  const k = scopeKey.value;
  const cur = current.value;
  return !!k && !!cur && drafts[k] !== cur.content;
});

const api = () => window.go?.main?.App;

/* 当前 tab 是否可编辑:没有对话 id(应用刚启动/未选对话)时后端给不出工作区文件路径 */
const editable = computed(() => !!current.value?.path);

/** 预算展示:AGENTS.md 不限(预算 0),记忆按字节上限 */
const budgetText = computed(() =>
  budget.value > 0
    ? `已用 ${used.value} / ${budget.value} 字节${overBudget.value ? '(超出上限,请精简后再保存)' : ''}`
    : `已用 ${used.value} 字节(本项目规范不设上限,但它每轮都注入,别写太长)`,
);

const load = async () => {
  // 三种失败原因分别给话,不再统一报「浏览器预览模式」——
  // 那句提示曾把「前端没有宿主」「exe 缺接口」「没有对话」混成一句,查不出到底哪一步不对。
  if (!window.go) {
    loadError.value = '浏览器预览模式(npm run dev)没有宿主,读不到这些文件';
    return;
  }
  const a = api();
  if (!a?.GetMemories) {
    loadError.value = '桌面端没有上下文接口(前端与 exe 版本不一致),请完全退出应用后重新打开';
    return;
  }
  loadError.value = '';
  try {
    const s = await a.GetMemories(props.convId || '');
    snap.value = s;
    drafts.agents = s.agents.content;
    drafts.project = s.project.content;
    drafts.global = s.global.content;
  } catch (e) {
    loadError.value = errText(e);
  } finally {
    loaded.value = true;
  }
};

/* 上下文构成(「上下文」tab):只读展示「这一轮到底发了什么、各自吃了多少」。
 * 切到该 tab 时向后端取一次,压缩成功后重取(压缩会改动摘要块与历史)。 */
const inspect = ref<WailsContextInspect | null>(null);
const inspectError = ref('');
const inspectBusy = ref(false);

const loadInspect = async () => {
  if (!props.onInspect || inspectBusy.value) return;
  inspectBusy.value = true;
  inspectError.value = '';
  try {
    /* 数组字段兜底:后端返回 null 时模板里的 `.length` 会抛 TypeError,
     * 而渲染期异常会让整个弹层被 Vue 换成注释节点(面板凭空消失,开合状态却仍是
     * 「打开」,再点顶栏按钮也打不开)。API 边界一律归一化成空数组。 */
    const res = await props.onInspect();
    inspect.value = { ...res, items: Array.isArray(res?.items) ? res.items : [] };
  } catch (e) {
    inspectError.value = errText(e);
  } finally {
    inspectBusy.value = false;
  }
};

/* 最近压缩记录:回答「上一次压了多少、省了多少、花了多久」。
 * 拉取失败不报错(只是少一块信息),不打断面板其它部分。 */
const history = ref<WailsCompactRecord[]>([]);
const loadHistory = async () => {
  if (!props.onHistory) return;
  try {
    /* 同 loadInspect:后端没有记录时可能给回 null(Go 的 nil 切片),这里归一化成空数组 */
    const list = await props.onHistory();
    history.value = Array.isArray(list) ? list : [];
  } catch {
    history.value = [];
  }
};

/** 耗时展示:走全站统一 formatDuration(不足 1 秒显示毫秒,分钟级折成「分 秒」);0 值留空 */
const fmtDur = (ms: number): string => (ms <= 0 ? '' : formatDuration(ms, true));

/** 压缩方式的中文名(徽标文案) */
const modeLabel = (m: string): string =>
  ({ digest: '确定性瘦身', oneshot: '单次摘要', subagent: '子 agent' })[m] || m;

/** 记录时刻只显示时分(同一天的多条记录看先后即可) */
const fmtAt = (iso: string): string => {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const p = (n: number) => String(n).padStart(2, '0');
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
};

/** 省下的比例(回滚记录显示 0%) */
const savedPct = (r: WailsCompactRecord): string => {
  if (!r.beforeTokens || r.afterTokens >= r.beforeTokens) return '0%';
  return `${Math.round((1 - r.afterTokens / r.beforeTokens) * 100)}%`;
};

/** 占用百分比(相对上下文窗口) */
const usedPct = computed(() => {
  const v = inspect.value;
  if (!v || v.limit <= 0) return 0;
  return Math.min(100, Math.round((v.totalTokens / v.limit) * 1000) / 10);
});

/** 已到压缩触发线(与引擎的判定同口径) */
const overThreshold = computed(() => {
  const v = inspect.value;
  return !!v && v.triggerTokens > 0 && v.totalTokens >= v.triggerTokens;
});

/** 类型徽标:只写「这一项是什么」,不和 label 重复(label 只带徽标说不了的信息) */
const kindLabel = (k: string): string =>
  ({ system: '系统', tools: '工具', summary: '摘要', user: '用户', assistant: '助手', tool: '工具结果' })[k] || k;

/* 单项详情(点开清单某一行):清单本身只有预览,全文按需向后端取一次。
 * 详情是叠在弹层之上的第二层浮层,关掉它不影响面板本身。 */
const detail = ref<WailsContextInspectDetail | null>(null);
const detailError = ref('');
const detailBusy = ref(false);

const openDetail = async (item: WailsContextInspect['items'][number], index: number) => {
  if (detailBusy.value) return;
  detailBusy.value = true;
  detailError.value = '';
  /* 先用预览占位再等全文:大消息的往返有延迟,不能让用户对着空弹层以为点空了 */
  detail.value = {
    index,
    kind: item.kind,
    label: item.label,
    tokens: item.tokens,
    chars: item.chars,
    text: item.preview,
    truncated: false,
  };
  try {
    if (!props.onInspectDetail) throw new Error('桌面端没有上下文详情接口(前端与 exe 版本不一致)');
    detail.value = await props.onInspectDetail(index);
  } catch (e) {
    detailError.value = errText(e);
  } finally {
    detailBusy.value = false;
  }
};

const closeDetail = () => {
  detail.value = null;
  detailError.value = '';
};

/* 关层保护:草稿有改动时按两次才关(第一次只提示),遮罩点击与 Esc 同一口径,避免手滑丢改动 */
let closeArmed = false;

/* 手动压缩(「上下文」tab):后端会起一个压缩子 agent 逐段读原文,同步跑几分钟很正常。
 * 运行态在 App 层的 compactRun 里(面板关掉也不会丢),本层只负责触发与错误提示;
 * 历史组装与 compacted 回写在 App 侧的 onCompress 里。 */
const compressBusyLocal = ref(false);
const compressError = ref('');
const compressDone = ref('');

/** 本对话正在压缩(自动或手动):压缩中把「上下文」tab 换成过程视图,
 *  关闭面板前也要确认 —— 用户明确要求「关掉弹层时提示正在进行压缩」 */
const compressing = computed(() => !!props.compactRun && !props.compactRun.finished);
/** 手动压缩才停得掉(自动压缩跟随本轮回复) */
const canStopCompress = computed(() => compressing.value && props.compactRun?.source === 'manual');
const compressBusy = computed(() => compressBusyLocal.value || compressing.value);

/** 结束后是否还留着过程视图:只有**失败**才保留(那几十行日志是唯一诊断材料)。
 *  成功/取消照常回到清单 —— 否则重新打开面板时还挂着上次的日志,看着像又压了一次。 */
const hideFinished = ref(false);
watch(
  () => [compressing.value, props.compactRun?.startedAt] as const,
  ([busy]) => {
    if (busy) hideFinished.value = false;
  }
);
const hideFinishedRun = () => {
  hideFinished.value = true;
};
const processRun = computed(() => {
  const r = props.compactRun;
  if (!r) return null;
  if (!r.finished) return r;
  if (!r.error) return null;
  return hideFinished.value ? null : r;
});

/** 哪一档正在跑:点了「保留质量」就让那颗按钮自己变成「压缩中…」。
 *  用户明确要求「压缩开始后上方那排按钮不要动,压缩按钮直接变成压缩中的状态并附加动画」——
 *  旧实现是把整个 tab 换成过程视图,按钮消失、位置全变,这正是「界面有问题」。 */
const runQuality = computed(() => props.compactRun?.quality || '');

/** 已用秒数:压缩可能要跑几分钟,秒数只能自己数(与状态栏同一口径) */
const nowMs = ref(Date.now());
let tick: number | null = null;
const elapsed = computed(() => {
  const r = props.compactRun;
  return r ? compactRunSeconds(r, nowMs.value) : 0;
});

/** 阶段文案(与 CompactProgress 共用同一套词,见 utils/compact.ts) */
const phaseText = computed(() => {
  const r = props.compactRun;
  if (!r) return '';
  const p = COMPACT_PHASE_LABELS[r.phase] || '进行中';
  return r.total > 0 ? `${p} · ${r.done}/${r.total} 段` : p;
});

const runCompress = async (quality: 'quality' | 'max') => {
  if (compressBusy.value || !props.onCompress) return;
  compressBusyLocal.value = true;
  compressError.value = '';
  compressDone.value = '';
  try {
    const r = await props.onCompress(quality);
    compressDone.value = `已压缩:整理 ${r.coveredCount} 条历史,摘要 ${r.summary.length} 字(下一次发送起生效)`;
    void loadInspect();
    void loadHistory();
  } catch (e) {
    compressError.value = errText(e);
  } finally {
    compressBusyLocal.value = false;
  }
};

const switchTab = (scope: TabKey) => {
  active.value = scope;
  error.value = '';
  hint.value = '';
  compressError.value = '';
  closeArmed = false;
  if (scope === 'compact') {
    void loadInspect();
    void loadHistory();
  }
};

/* 标签页是动态的(某份文件还不存在 / 没有工作区时对应标签不显示):
 * 当前选中项变得不可见时退到第一个可见的,并把它需要的只读数据拉起来 */
watch(
  [visibleTabs, loaded],
  () => {
    if (!loaded.value) return;
    const list = visibleTabs.value;
    if (!list.length) return;
    if (list.some((t) => t.scope === active.value)) return;
    switchTab(list[0].scope);
  },
  { immediate: true },
);

/** 丢弃草稿,回到该份记忆已保存的内容 */
const restore = () => {
  const k = scopeKey.value;
  if (!k || !current.value) return;
  drafts[k] = current.value.content;
  error.value = '';
  hint.value = '';
  closeArmed = false;
};

const save = async () => {
  const a = api();
  const k = scopeKey.value;
  if (!k) return;
  if (!a?.SaveMemory || saving.value || !dirty.value || overBudget.value || !editable.value) return;
  saving.value = true;
  error.value = '';
  hint.value = '';
  try {
    const file = await a.SaveMemory(props.convId || '', k, drafts[k]);
    if (snap.value) snap.value[k] = file;
    drafts[k] = file.content;
    hint.value =
      k === 'agents'
        ? '已保存,下一轮对话即生效(AGENTS.md 不在影子仓库里自动提交,需要时自行 git commit)'
        : '已保存,下一轮对话即生效';
    closeArmed = false;
  } catch (e) {
    error.value = errText(e);
  } finally {
    saving.value = false;
  }
};

/* 关层保护:草稿有改动时按两次才关(第一次只提示),遮罩点击与 Esc 同一口径,避免手滑丢改动。
 * 压缩进行中另有一层确认:用户要能选「后台继续并关闭 / 取消压缩并关闭 / 继续等待」。 */
const closeWhileCompressing = ref(false);
const tryClose = () => {
  if (compressing.value) {
    closeWhileCompressing.value = true;
    return;
  }
  if (dirty.value && !closeArmed) {
    closeArmed = true;
    hint.value = '有未保存的改动:再点一次关闭(或按一次 Esc)放弃改动,或先点保存/还原';
    return;
  }
  props.onClose();
};

/** 压缩进行中选「取消压缩并退出」:先取消后端压缩,再关面板。
 *  「等待压缩完成」只是收起确认层(留在面板里看过程)。 */
const closeCancelCompressing = () => {
  if (canStopCompress.value) props.onCancelCompact?.();
  closeWhileCompressing.value = false;
  props.onClose();
};

const onKey = (e: KeyboardEvent) => {
  if (e.key !== 'Escape') return;
  /* 关闭确认层在最上面:Esc 先撤掉它,再轮到详情浮层与面板本身 */
  if (closeWhileCompressing.value) {
    closeWhileCompressing.value = false;
    return;
  }
  /* 详情浮层叠在面板之上:Esc 先关它,再按一次才轮到面板本身 */
  if (detail.value) {
    closeDetail();
    return;
  }
  tryClose();
};
onMounted(() => {
  void load();
  window.addEventListener('keydown', onKey);
});
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));

/* 压缩中才需要每秒刷新已用秒数(不压缩时白跑一个定时器没意义) */
watch(
  compressing,
  (v) => {
    if (tick !== null) {
      window.clearInterval(tick);
      tick = null;
    }
    if (!v) return;
    nowMs.value = Date.now();
    tick = window.setInterval(() => (nowMs.value = Date.now()), 1000);
  },
  { immediate: true },
);
onBeforeUnmount(() => {
  if (tick !== null) window.clearInterval(tick);
  tick = null;
});
</script>

<template>
  <Portal>
    <div class="overlay" v-dismiss="tryClose">
      <!-- 骨架与设置弹层同一套(settings-dialog / settings-head / settings-tabs / set-tab):
           两者都是「顶栏/底栏色块 + pane 底 + 内容卡片」的浮层语言,尺寸也一致,
           不要再退回 .dialog-head 那套描边骨架 -->
      <div class="dialog settings-dialog mem-dialog" role="dialog" aria-label="上下文" @click.stop>
        <div class="settings-head">
          <span class="settings-title"><span class="mono">CONTEXT</span>上下文</span>
          <!-- 分类标签就在标题栏内,紧贴标题左对齐 -->
          <div class="settings-tabs" role="tablist" aria-label="文件范围">
            <button
              v-for="t in visibleTabs"
              :key="t.scope"
              class="set-tab"
              :class="{ active: t.scope === active }"
              role="tab"
              :aria-selected="t.scope === active"
              :title="t.hint"
              @click="switchTab(t.scope)"
            >
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                <template v-if="t.scope === 'agents'"><path d="M8 3h8l4 4v14H4V3h4Z" /><path d="M8 10h8M8 14h6" /></template>
                <template v-else-if="t.scope === 'project'"><path d="M6 3h12v18l-6-4-6 4V3Z" /></template>
                <template v-else-if="t.scope === 'global'"><circle cx="12" cy="12" r="9" /><path d="M3 12h18M12 3c2.6 2.7 2.6 15.3 0 18" /></template>
                <template v-else><path d="M4 6h16M4 12h10M4 18h6" /><path d="m16 15 4 3-4 3" /></template>
              </svg>
              <span class="set-tab-label" :data-label="t.label">{{ t.label }}</span>
              <span
                v-if="tabDirty(t.scope)"
                class="mem-dot"
                title="有未保存的改动"
              ></span>
            </button>
          </div>
          <button class="icon-btn" title="关闭" aria-label="关闭上下文面板" @click="tryClose">
            <CloseIcon />
          </button>
        </div>
        <template v-if="loadError">
          <div class="mem-empty">{{ loadError }}</div>
        </template>
        <template v-else>
        <!-- 压缩进行中关面板:弹一层确认,只有两个选择。
             用户明确要求:「取消压缩并退出」/「等待压缩完成」——
             「顺手关掉界面但压缩还在跑」正是这次要消灭的黑箱。 -->
        <div
          v-if="closeWhileCompressing"
          class="mem-ask-layer"
          v-dismiss="() => (closeWhileCompressing = false)"
        >
          <div class="mem-ask-box" role="alertdialog" aria-label="压缩尚未完成" @click.stop>
            <div class="mem-ask-title">压缩尚未完成</div>
            <div class="mem-ask-text">
              压缩子 agent 还在读取并整理历史,现在关掉界面不会停下它。要取消这次压缩并退出吗?
            </div>
            <div class="mem-ask-acts">
              <button class="btn-outline" @click="closeCancelCompressing">取消压缩并退出</button>
              <button class="btn-solid" @click="closeWhileCompressing = false">等待压缩完成</button>
            </div>
          </div>
        </div>
        <!-- 「上下文」tab:先看清当前上下文的占用与构成,再决定要不要手动压缩。
             压缩开始后**顶部这一块不换不挪**(概要卡与按钮原地不动,按钮自己变成
             「压缩中…」+ 转动圈),只有下方清单区换成压缩过程日志 ——
             旧实现是整块换成过程视图,按钮消失、位置全变。 -->
        <div v-if="active === 'compact'" class="settings-body">
          <!-- 概要卡与压缩操作固定在顶部,不随清单滚动:滚动区域只剩「构成清单」,
               看长清单时占用数字与压缩按钮仍然在眼前 -->
          <div class="ctx-pinned">
            <!-- 概要:总占用 / 窗口 / 阈值刻度 / 三块明细 + 压缩与刷新 -->
            <div class="ctx-overview">
              <div class="ctx-head">
                <span class="ctx-usage">
                  <b>{{ fmtTokens(inspect?.totalTokens ?? 0) }}</b>
                  <span class="ctx-usage-sub">
                    / {{ fmtTokens(inspect?.limit ?? 0) }} token · {{ usedPct }}%<template v-if="inspect?.model">
                      · {{ inspect.model }}</template
                    >
                  </span>
                </span>
                <div class="flex-1"></div>
                <span v-if="overThreshold" class="ctx-badge">已到压缩阈值</span>
                <div class="ctx-actions">
                  <button
                    class="btn-solid ctx-compress"
                    :disabled="compressBusy || !onCompress"
                    :title="
                      compressing && runQuality === 'quality'
                        ? '正在压缩:子 agent 逐段读取并整理,可能需要几分钟'
                        : '结论、待办、约束与关键路径都留住(宁可长一些,也不丢信息)'
                    "
                    @click="runCompress('quality')"
                  >
                    <span
                      v-if="compressing && runQuality === 'quality'"
                      class="flex-none w-3 h-3 rounded-full border-2 border-on-gold/40 border-t-on-gold animate-spin"
                      aria-hidden="true"
                    ></span>
                    <span>{{ compressing && runQuality === 'quality' ? '压缩中…' : '保留质量' }}</span>
                  </button>
                  <button
                    class="btn-outline ctx-compress"
                    :disabled="compressBusy || !onCompress"
                    :title="
                      compressing && runQuality === 'max'
                        ? '正在压缩:子 agent 逐段读取并整理,可能需要几分钟'
                        : '只保留之后仍然有用的结论与待办,过程与试错细节全部丢弃'
                    "
                    @click="runCompress('max')"
                  >
                    <span
                      v-if="compressing && runQuality === 'max'"
                      class="flex-none w-3 h-3 rounded-full border-2 border-border border-t-status animate-spin"
                      aria-hidden="true"
                    ></span>
                    <span>{{ compressing && runQuality === 'max' ? '压缩中…' : '极致压缩' }}</span>
                  </button>
                  <button
                    class="btn-outline"
                    :disabled="inspectBusy || !onInspect"
                    title="重新读取当前上下文(压缩或发送后数字会变)"
                    @click="loadInspect"
                  >
                    {{ inspectBusy ? '读取中…' : '刷新' }}
                  </button>
                </div>
              </div>
              <div class="ctx-bar" :title="`已用 ${fmtTokens(inspect?.totalTokens ?? 0)} / ${fmtTokens(inspect?.limit ?? 0)} token`">
                <div class="ctx-bar-fill" :class="{ 'is-over': overThreshold }" :style="{ width: usedPct + '%' }"></div>
                <div
                  v-if="inspect && inspect.thresholdPct > 0"
                  class="ctx-bar-mark"
                  :style="{ left: Math.min(100, inspect.thresholdPct) + '%' }"
                  :title="`压缩阈值 ${inspect.thresholdPct}%`"
                ></div>
              </div>
              <div v-if="inspect" class="ctx-meta">
                <span>固定开销 {{ fmtTokens(inspect.fixedTokens) }}(提示词 {{ fmtTokens(inspect.systemTokens) }} · 工具 {{ fmtTokens(inspect.schemaTokens) }})</span>
                <span>消息 {{ fmtTokens(inspect.messageTokens) }} · {{ inspect.messageCount }} 条</span>
                <span>可压缩 {{ inspect.compactable }} 条 / 保留 {{ inspect.retained }} 条</span>
                <span v-if="inspect.triggerTokens > 0">触发线 {{ fmtTokens(inspect.triggerTokens) }}</span>
              </div>
              <!-- 最近几次压缩:压前 → 压后、方式、耗时。用户要能回答「上次压了多少、省了多少」 -->
              <div v-if="history.length" class="ctx-meta ctx-history">
                <span class="ctx-history-title">最近压缩</span>
                <span
                  v-for="(r, i) in history.slice(0, 3)"
                  :key="r.at + i"
                  class="ctx-history-item"
                  :title="
                    r.inflated
                      ? '压缩后占用没有下降,已回滚(历史保持不变)'
                      : `摘要 ${r.summaryRunes} 字 · 保留用户原话 ${r.keptUserMsgs} 条 · 覆盖 ${r.segments} 段`
                  "
                >
                  {{ fmtAt(r.at) }} · {{ modeLabel(r.mode) }} · {{ fmtTokens(r.beforeTokens) }} →
                  {{ fmtTokens(r.afterTokens) }}
                  <b class="ctx-history-saved">省 {{ savedPct(r) }}</b
                  ><template v-if="r.durationMs > 0"> · {{ fmtDur(r.durationMs) }}</template
                  ><template v-if="r.inflated"> · 已回滚</template>
                </span>
              </div>
            </div>
            <!-- 状态行与说明同占一行位置:有状态时顶掉默认说明,布局不跳。
                 压缩中在这里原地显示阶段/段进度/已用秒数,不另起一块 -->
            <div v-if="compressing" class="ctx-status is-hint ctx-live">
              <span
                class="flex-none w-3 h-3 rounded-full border-2 border-border border-t-status animate-spin"
                aria-hidden="true"
              ></span>
              <FelixScene scene="pack" class="size-6" />
              <span class="ctx-live-text">压缩中,请等待 · {{ phaseText }} · 已用 {{ elapsed }}s</span>
              <div class="flex-1"></div>
              <button
                v-if="canStopCompress"
                class="btn-outline text-[11px] px-2 py-1"
                title="停止这次压缩(已读过的段会留在笔记里,下次可复用)"
                @click="onCancelCompact"
              >
                停止压缩
              </button>
            </div>
            <!-- 失败的运行:过程日志保留(那几十行是唯一诊断材料),点「收起」才清 -->
            <div v-else-if="processRun" class="ctx-status is-error ctx-live">
              <span class="ctx-live-text">
                {{ processRun.canceled ? '压缩已取消' : '压缩失败' }}:{{ processRun.error || '—' }}
              </span>
              <div class="flex-1"></div>
              <button class="btn-outline text-[11px] px-2 py-1" @click="hideFinishedRun">收起</button>
            </div>
            <div v-else-if="compressError" class="ctx-status is-error">{{ compressError }}</div>
            <div v-else-if="compressDone" class="ctx-status is-hint">{{ compressDone }}</div>
            <div v-else class="ctx-status">
              压缩只处理清单里「可压缩」的部分,已被压缩过的不再重复处理;最近两个回合与当前回合的尾部原样保留。
            </div>
          </div>
          <!-- 下方区域:压缩中(或失败的日志还没收起)是过程日志 ——
               每次模型请求 / 工具调用 / 输出 / 用量一行,新的插入到最上边;
               其余时候是上下文构成清单 -->
          <CompactLog
            v-if="processRun"
            fill
            :logs="processRun.logs"
            :started-at="processRun.startedAt"
            empty="等待子 agent 的第一次请求…(期间网关持续有请求是正常的)"
          />
          <div v-else class="ctx-scroll">
            <div v-if="inspectError" class="mem-note is-error">{{ inspectError }}</div>
            <!-- 构成清单:system prompt → 工具 schema → 摘要块 → 逐条消息,顺序即发送顺序。
                 每一行可点开看全文(清单只带一行预览) -->
            <div v-else-if="inspect && inspect.items.length" class="ctx-list">
              <button
                v-for="(it, i) in inspect.items"
                :key="i"
                class="ctx-item"
                :title="`查看详情:${kindLabel(it.kind)}${it.label ? ' · ' + it.label : ''}`"
                @click="openDetail(it, i)"
              >
                <span class="ctx-kind" :class="'is-' + it.kind">{{ kindLabel(it.kind) }}</span>
                <span v-if="it.label" class="ctx-label">{{ it.label }}</span>
                <span class="ctx-preview" :title="it.preview">{{ it.preview }}</span>
                <span class="ctx-tok">{{ fmtTokens(it.tokens) }}</span>
              </button>
            </div>
            <div v-else class="mem-note">
              {{ inspectBusy ? '正在读取当前上下文…' : '当前对话还没有可发送的内容(新对话只有固定开销)' }}
            </div>
          </div>
        </div>
        <div v-else class="settings-body">
          <div class="mem-path flex items-center gap-2">
            <span class="flex-1 min-w-0 truncate" :title="current?.path">{{ current?.path || '—' }}</span>
            <RevealButton v-if="current?.path" :path="current.path" />
          </div>
          <div class="mem-edit">
            <TextEditor
              v-model="draft"
              class="mem-area"
              :disabled="!editable"
              :placeholder="
                editable
                  ? active === 'agents'
                    ? '暂无项目规范:写本工作区的目录约定、构建与验证命令等,每轮都会读到'
                    : '暂无记忆内容:每行一条,模型每一轮对话都会读到它'
                  : '当前没有打开的对话,本项目规范与工作区记忆不可读写;切到「全局记忆」仍可编辑'
              "
              aria-label="文件内容"
            />
            <FelixScene v-if="editable && !draft" scene="notes" class="mem-illustration" />
          </div>
          <div v-if="error" class="mem-note is-error">{{ error }}</div>
          <div v-else-if="hint" class="mem-note is-hint">{{ hint }}</div>
          <div v-else-if="!editable" class="mem-note">当前没有打开的对话,本项目规范与工作区记忆暂不可编辑。</div>
          <div class="mem-foot">
            <span class="mem-budget" :class="overBudget ? 'is-over' : ''">{{ budgetText }}</span>
            <div class="flex-1"></div>
            <button
              class="btn-outline"
              :disabled="!editable || !dirty || saving"
              title="丢弃改动,回到已保存的内容"
              @click="restore"
            >
              还原
            </button>
            <button
              class="btn-solid"
              :disabled="!editable || !dirty || saving || overBudget"
              title="保存后下一轮对话即生效"
              @click="save"
            >
              {{ saving ? '保存中…' : '保存' }}
            </button>
          </div>
        </div>
        </template>
      </div>
    </div>
  </Portal>

  <!-- 单项详情:叠在面板之上的第二层浮层(单独 Portal,Vue 按 DOM 顺序叠在面板之后)。
       清单只带一行预览,全文在这里看;工具 schema 项给的是随请求发出去的那份 JSON -->
  <Portal v-if="detail">
    <div class="overlay" v-dismiss="closeDetail">
      <div class="dialog settings-dialog ctx-detail-dialog" role="dialog" aria-label="上下文详情" @click.stop>
        <div class="settings-head">
          <span class="settings-title">
            <span class="mono">ITEM</span>{{ kindLabel(detail.kind) }}<template v-if="detail.label">
              · {{ detail.label }}</template
            >
          </span>
          <div class="flex-1"></div>
          <span class="ctx-detail-meta">
            {{ fmtTokens(detail.tokens) }} token · {{ detail.chars }} 字<template v-if="detail.truncated">
              · 已截断</template
            >
          </span>
          <button class="icon-btn" title="关闭" aria-label="关闭上下文详情" @click="closeDetail">
            <CloseIcon />
          </button>
        </div>
        <div class="ctx-detail-body">
          <div v-if="detailError" class="mem-note is-error">{{ detailError }}</div>
          <pre v-else class="ctx-detail-text">{{ detailBusy ? '读取中…' : detail.text }}</pre>
        </div>
      </div>
    </div>
  </Portal>
</template>

<style scoped>
/* 本层只写设置弹层没覆盖的部分(路径行 / 编辑卡片 / 提示行 / 底栏),
 * 标题栏、tab、按钮一律复用全局的 settings-* / set-tab / btn-* 类,两边才不会各长各的。 */

/* tab 上的「有未保存改动」圆点(设置里同类小标记叫 .nav-count) */
.mem-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  margin-left: 2px;
  border-radius: 50%;
  flex: none;
  background: var(--status);
}

/* 路径行:单行省略,弹层变宽后仍不换行挤占编辑区;
 * 左右内边距 20px = settings-content 的 px-5,与设置正文左边缘对齐 */
.mem-path {
  flex: none;
  padding: 16px 20px 8px;
  font-size: 11px;
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 编辑区:等宽字体便于按行看条目;高度跟随弹层,不再需要手动 resize 拖拽 */
.mem-illustration { position: absolute; right: 44px; bottom: 8px; height: min(28%, 118px); aspect-ratio: 1; }
.mem-edit:focus-within .mem-illustration { display: none; }
.mem-edit {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  padding: 0 20px 8px;
}
/* 编辑器 = 弹层底(--pane)上的一张 --bg 卡片,与设置里 .section 卡片同一层次语言:
 * 不用描边,靠底色差区分;聚焦时才补一圈主色柔光(设置的输入控件同款) */
.mem-area {
  flex: 1;
  width: 100%;
  resize: none;
  padding: 14px 16px;
  border: 0;
  border-radius: var(--card-radius);
  background: var(--bg);
  color: var(--text);
  font-family: ui-monospace, 'Cascadia Code', Consolas, 'Courier New', monospace;
  font-size: 12.5px;
  line-height: 1.7;
  outline: none;
  transition: box-shadow 0.15s;
}
.mem-area:focus {
  box-shadow: var(--focus-ring);
}
.mem-area:disabled {
  opacity: 0.6;
  cursor: default;
}

.mem-note {
  flex: none;
  padding: 0 20px 8px;
  font-size: 11px;
  color: var(--text-secondary);
}
.mem-note.is-error {
  color: var(--error);
}
.mem-note.is-hint {
  color: var(--success);
}

/* 关闭确认层:叠在弹层内容之上的一小块,不是内联条 ——
 * 内联条容易被当成普通提示扫过去(用户要的是「必须选一个才能关」)。
 * 遮罩用 v-dismiss(按下/抬起都在遮罩上才算单击),点空白等价于「等待压缩完成」。
 * 定位基准是弹窗自身:.dialog 本身没有 position(见 tailwind.css),这里补上。 */
.mem-dialog {
  position: relative;
}
.mem-ask-layer {
  position: absolute;
  inset: 0;
  z-index: 5;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: color-mix(in srgb, var(--pane) 62%, transparent);
  backdrop-filter: blur(2px);
  border-radius: inherit;
}
.mem-ask-box {
  width: 100%;
  max-width: 380px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 16px;
  border-radius: var(--card-radius);
  border: 1px solid var(--border);
  background: var(--bg);
  box-shadow: var(--shadow-pop);
}
.mem-ask-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.mem-ask-text {
  font-size: 11.5px;
  line-height: 1.7;
  color: var(--text-secondary);
}
.mem-ask-acts {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

/* 操作行:与设置的内容区同一语言 —— 直接浮在弹层底(--pane)上,不描边、不铺色块:
 * 底栏若铺 --sidebar,深色主题下它与编辑卡片同为 --bg,中间那道缝隙会把底栏切成
 * 「又一张卡片」,反而多出一层。上下留白与 settings-content 的 px-5 / pb-6 对齐 */
.mem-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 20px 16px;
}
.mem-budget {
  font-size: 11px;
  color: var(--text-secondary);
}
.mem-budget.is-over {
  color: var(--error);
}

.mem-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 13px;
  color: var(--text-secondary);
}

/* 「上下文」tab:概要(固定) → 构成清单(滚动)两段。概要卡与压缩按钮不跟随滚动,
 * 只有清单在弹层内部滚动 —— 清单可能上百条,不能让数字和按钮跟着划走 */
.ctx-pinned {
  flex: none;
  min-width: 0;
}
.ctx-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding-top: 2px;
}
/* 概览 = 弹层底(--pane)上的一张 --bg 卡片,与设置里的 .section 同一层次语言 */
.ctx-overview {
  margin: 8px 20px 4px;
  padding: 12px 14px;
  border-radius: var(--card-radius);
  background: var(--bg);
}
.ctx-head {
  display: flex;
  align-items: center;
  gap: 10px;
}
/* 压缩两档 + 刷新并排:都是概要卡内的操作,不另起一行 */
.ctx-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
}
/* 压缩中按钮文案变成「压缩中…」(多一个转动圈):给固定最小宽度,
 * 否则按钮一变宽,整排右对齐的按钮会整体左移 —— 用户要求「上方那排按钮不要动」 */
.ctx-compress {
  min-width: 92px;
}
/* 压缩中的状态行:转动圈 + 阶段/段进度/已用秒数 + 停止按钮,单行不换行 */
.ctx-live {
  display: flex;
  align-items: center;
  gap: 8px;
}
.ctx-live-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ctx-usage {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
}
.ctx-usage b {
  font-size: 1.15em;
  font-weight: 600;
  letter-spacing: 0.01em;
}
.ctx-usage-sub {
  font-size: 11px;
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
/* 已达阈值:与状态栏的警示同色,而不是新造一个红 */
.ctx-badge {
  flex: none;
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 999px;
  color: var(--warning);
  background: var(--warning-soft);
}
.ctx-bar {
  position: relative;
  height: 6px;
  margin-top: 10px;
  border-radius: 999px;
  background: var(--default);
  overflow: hidden;
}
.ctx-bar-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--status);
  transition: width 0.2s;
}
.ctx-bar-fill.is-over {
  background: var(--warning);
}
/* 阈值刻度:细线画在设置值上(与状态栏同口径:窗口 × 阈值%) */
.ctx-bar-mark {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 2px;
  background: var(--text-secondary);
  opacity: 0.7;
}
.ctx-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 14px;
  margin-top: 8px;
  font-size: 11px;
  color: var(--text-secondary);
}

/* 最近压缩记录:与上面那行构成明细同一档字号,单独一条虚线隔开 */
.ctx-history {
  padding-top: 6px;
  margin-top: 6px;
  border-top: 1px dashed var(--border);
}
.ctx-history-title {
  color: var(--text-secondary);
}
.ctx-history-item {
  white-space: nowrap;
}
.ctx-history-saved {
  color: var(--status);
  font-weight: 600;
}

/* 构成清单:一行一项,预览单行省略(全文看 toolcache / 工作区) */
.ctx-list {
  padding: 4px 20px 8px;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.ctx-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 5px 8px;
  border: 0;
  border-radius: var(--ctrl-radius);
  background: transparent;
  color: var(--text);
  font: inherit;
  font-size: 12px;
  text-align: left;
  cursor: pointer;
}
.ctx-item:hover {
  background: var(--hover-overlay);
}
.ctx-item:focus-visible {
  outline: none;
  box-shadow: var(--focus-ring);
}
.ctx-kind {
  flex: none;
  min-width: 34px;
  text-align: center;
  font-size: 10.5px;
  padding: 1px 0;
  border-radius: var(--xs-radius);
  color: var(--text-secondary);
  background: var(--bg);
}
.ctx-kind.is-system,
.ctx-kind.is-tools,
.ctx-kind.is-summary {
  color: var(--status);
}
.ctx-label {
  flex: none;
  max-width: 40%;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.ctx-preview {
  flex: 1;
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--text-secondary);
  font-size: 11.5px;
}
.ctx-tok {
  flex: none;
  font-variant-numeric: tabular-nums;
  color: var(--text-secondary);
  font-size: 11.5px;
}

/* 「上下文」tab:固定行的状态/说明,有状态时顶掉默认说明(高度一致,不跳) */
.ctx-status {
  padding: 4px 20px 2px;
  font-size: 11px;
  line-height: 1.6;
  color: var(--text-secondary);
}
.ctx-status.is-hint {
  color: var(--success);
}
.ctx-status.is-error {
  color: var(--error);
}

/* 单项详情浮层:比面板小一号,正文是等宽全文(工具结果/schema JSON 按原样看) */
.ctx-detail-dialog {
  width: 760px;
  height: 560px;
}
.ctx-detail-meta {
  flex: none;
  font-size: 11px;
  color: var(--text-secondary);
}
.ctx-detail-body {
  flex: 1;
  min-height: 0;
  display: flex;
  padding: 12px 20px 16px;
}
.ctx-detail-text {
  flex: 1;
  min-height: 0;
  margin: 0;
  overflow: auto;
  padding: 12px 14px;
  border-radius: var(--card-radius);
  background: var(--bg);
  color: var(--text);
  font-family: ui-monospace, 'Cascadia Code', Consolas, 'Courier New', monospace;
  font-size: 12.5px;
  line-height: 1.7;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
