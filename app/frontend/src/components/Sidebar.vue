<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue';
import type { CSSProperties } from 'vue';
import type { Conversation, HistoryMode } from '../types';
import { GROUP_ORDER } from '../types';
import { flushPendingWrites, useLocalStorage } from '../composables/useLocalStorage';
import { baseNameOf, compareWorkspaceKeys, isTempWorkspace, normPath } from '../utils/workspace';
import {
  ChatBubbleIcon,
  ChevronDownIcon,
  FolderIcon,
  FolderPlusIcon,
  ListBoxIcon,
  PinIcon,
  SparkIcon,
  TrashIcon,
  WorkspaceBoardIcon,
} from './icons';
import SidebarConvItem from './SidebarConvItem.vue';
import SidebarHistoryPage from './SidebarHistoryPage.vue';

const props = defineProps<{
  conversations: Conversation[];
  activeId: string | null;
  /** 等待用户操作的对话集合(工具授权确认 / ask_user 表单待回答) */
  waitingIds?: Set<string>;
  /** 任务已完成、用户尚未查看的对话集合(历史栏显示完成标识) */
  doneIds?: Set<string>;
  /** 展示模式:list = 时间分组平铺;group = 按工作区(项目)分组 */
  mode: HistoryMode;
  /** 临时工作区根目录(%AppData%\Felix\workspace),用于区分临时工作区与用户打开的文件夹;空 = 未知 */
  workspaceRoot?: string;
  groupCreated?: Record<string, number>;
  /** 保留空分组(设置项):开启后项目组的对话被删空时该组仍保留,可手动移除 */
  keepEmptyGroups?: boolean;
  /** 设置是否已从后端加载完成。加载完成前 keepEmptyGroups 只是默认值 false,
   *  「关闭开关就清空空分组条目」的逻辑必须先等它(见下方 watch)。 */
  settingsLoaded?: boolean;
  style?: CSSProperties;
  onOpenFolder: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
  /** 重命名对话(id, 新标题) */
  onRename: (id: string, title: string) => void;
  /** 置顶 / 取消置顶 */
  onPin: (id: string) => void;
  /** 把临时对话转为永久对话(弹层由 App 层给出) */
  onPromote: (id: string) => void;
  onMode: (m: HistoryMode) => void;
  /** 在指定工作区里新建一个对话:传组内任一对话 id(复用其工作区),或工作区路径(空分组用) */
  onNewInProject: (src: string) => void;
}>();

/** 该对话是不是临时对话(工作区位于临时工作区根目录下,或还没有工作区) */
const isTempConv = (c: Conversation): boolean => isTempWorkspace(c.workspace || '', props.workspaceRoot);

/** 分组模式下每组最多直接展示的对话条数,超出的折叠成一行「展开剩下的 N 个对话」 */
const GROUP_FOLD_LIMIT = 5;

/** 对话 id 里的创建毫秒(`id-<毫秒>-<序号>`,见 utils/ids):老数据没有 updatedAt 时的排序兜底 */
const idCreatedAt = (id: string): number => {
  const m = /^id-(\d+)/.exec(id || '');
  return m ? Number(m[1]) : 0;
};

/** 排序键:最后活动时刻(最近活动的在前)。缺 updatedAt 时退化成创建时刻,
 *  不会出现「没有时间戳的对话随机漂移」 */
const convSortKey = (c: Conversation): number => c.updatedAt ?? idCreatedAt(c.id);

interface ProjectGroup {
  /** 规范化后的工作区路径;临时对话组统一为空串(所有临时工作区合并成一组) */
  key: string;
  /** 组标题:用户打开的文件夹取文件夹名;临时对话固定为「临时对话」 */
  title: string;
  /** 完整工作区路径(临时对话组为空) */
  path: string;
  /** 是否临时工作区组(应用自建的 %AppData%\Felix\workspace\<对话id>) */
  temp: boolean;
  items: Conversation[];
}

interface ProjectGroupBase {
  key: string;
  title: string;
  path: string;
  temp: boolean;
  ids: string[];
}

interface SidebarLayout {
  pinned: string[];
  timeGroups: { name: string; ids: string[] }[];
  groups: ProjectGroupBase[];
}

/* 流式输出时 App 每帧都替换 conversations 数组引用,但影响侧栏「分组/排序」的只有
 * 少数几个字段。结构计算按这些字段做缓存,每帧只做一次 O(C) 的 id→最新对象映射,
 * 不再每帧对全部对话反复 filter + 分组 + sort。 */
const convById = computed(() => new Map(props.conversations.map((c) => [c.id, c])));
const layoutKey = computed(
  () =>
    props.workspaceRoot +
    '\u0000' +
    props.conversations
      .map((c) => [c.id, c.updatedAt ?? 0, c.pinned ? 1 : 0, c.group || '', (c.workspace || '').trim()].join('\u0001'))
      .join('\u0002')
);
let layoutCacheKey = '';
let layoutCache: SidebarLayout = { pinned: [], timeGroups: [], groups: [] };

const layoutStructure = computed<SidebarLayout>(() => {
  const key = layoutKey.value;
  if (key === layoutCacheKey) return layoutCache;
  layoutCacheKey = key;
  const convs = props.conversations;
  const pinned = convs.filter((c) => c.pinned).map((c) => c.id);
  const timeGroups = GROUP_ORDER.map((g) => ({
    name: g,
    ids: convs.filter((c) => !c.pinned && c.group === g).map((c) => c.id),
  })).filter((x) => x.ids.length > 0);

  /* 分组模式:按工作区归类成「项目」,组内按最新活动时刻倒序 */
  const byId = new Map(convs.map((c) => [c.id, c]));
  const map = new Map<string, ProjectGroupBase>();
  for (const c of convs) {
    if (c.pinned) continue;
    const ws = (c.workspace || '').trim();
    const normKey = normPath(ws);
    const temp = isTempConv(c);
    const groupKey = temp ? '' : normKey;
    let g = map.get(groupKey);
    if (!g) {
      g = { key: groupKey, title: temp ? '临时对话' : baseNameOf(ws), path: temp ? '' : ws, temp, ids: [] };
      map.set(groupKey, g);
    }
    g.ids.push(c.id);
  }
  for (const g of map.values()) {
    g.ids.sort((ia, ib) => {
      const a = byId.get(ia)!;
      const b = byId.get(ib)!;
      return convSortKey(b) - convSortKey(a) || idCreatedAt(ib) - idCreatedAt(ia);
    });
  }
  const groups = [...map.values()];
  layoutCache = { pinned, timeGroups, groups };
  return layoutCache;
});

// 只对稳定的分组索引分页，流式替换对话对象时不重新分片。首屏和当前对话所在页直接挂载。
const HISTORY_PAGE_SIZE = 50;
const timeGroups = computed(() => {
  let offset = 0;
  return layoutStructure.value.timeGroups.map((g) => {
    const pages = [];
    for (let i = 0; i < g.ids.length; i += HISTORY_PAGE_SIZE) {
      const ids = g.ids.slice(i, i + HISTORY_PAGE_SIZE);
      pages.push({ ids, eager: offset < HISTORY_PAGE_SIZE || (!!props.activeId && ids.includes(props.activeId)) });
      offset += ids.length;
    }
    return { name: g.name, pages };
  });
});
const pageItems = (ids: string[]) => ids.map((id) => convById.value.get(id)!);

const pinnedConvs = computed(() =>
  layoutStructure.value.pinned.map((id) => convById.value.get(id)).filter((c): c is Conversation => !!c)
);

/** 有对话的项目组(临时对话组除外) */
const liveProjectGroups = computed(() =>
  layoutStructure.value.groups.filter((g) => !g.temp).map((g) => ({ key: g.key, title: g.title, path: g.path }))
);

/** 「保留的空分组」:项目组的最后一个对话被删除后留下的占位(设置项「保留空分组」开启时才显示)。
 *  key = 规范化工作区路径;组内重新出现对话、或用户点「移除分组」时条目被删掉。
 *  持久化走 uistate(与 collapsedGroups 同一通道),重启后空分组还在。 */
interface KeptGroup {
  key: string;
  title: string;
  path: string;
}
const [keptGroups, setKeptGroups] = useLocalStorage<KeptGroup[]>('wrc-kept-empty-groups', []);

/* 组被删空 → 记成空分组。拿上一轮的组表比对:只关心「有→无」的项目组。
 * 置顶对话不属于任何分组:它有同工作区的对话被置顶时,组的消失只是被钉到顶部,
 * 取消置顶后组会自己回来,不该记成空分组(否则会出现一个和置顶对话同路径的空组)。
 * 临时对话组(工作区在 %AppData%\Felix\workspace 下)不参与:它们没有稳定路径,不保留。
 *
 * 前提是 root(临时工作区根目录)已知:props.workspaceRoot 启动时是异步拉到的,在那之前
 * isTempWorkspace 把空 root 当「未知」→ 临时对话会被当成项目组算进 liveProjectGroups,
 * 等 root 一到它们又集体消失 → 被误判成「组被删空」反复记进空分组(重启后又冒出来的
 * 幽灵空分组就是这么来的)。所以 root 未知时不比对、也不建立基线。 */
let prevLiveGroups: KeptGroup[] | null = null;
watch(liveProjectGroups, (now) => {
  if (!props.workspaceRoot) {
    prevLiveGroups = null;
    return;
  }
  if (prevLiveGroups && props.keepEmptyGroups && props.settingsLoaded) {
    const alive = new Set(now.map((g) => g.key));
    const pinnedKeys = new Set(
      props.conversations.filter((c) => c.pinned && !isTempConv(c)).map((c) => normPath(c.workspace || ''))
    );
    const gone = prevLiveGroups.filter(
      (g) => !alive.has(g.key) && !pinnedKeys.has(g.key) && !isTempWorkspace(g.path, props.workspaceRoot)
    );
    if (gone.length) {
      setKeptGroups((prev) => {
        const have = new Set(prev.map((g) => g.key));
        const add = gone.filter((g) => !have.has(g.key)).map((g) => ({ key: g.key, title: g.title, path: g.path }));
        return add.length ? [...prev, ...add] : prev;
      });
    }
  }
  prevLiveGroups = now;
});

/* 组里又有对话了 → 作废对应的空分组条目;关闭开关时整份清掉(重新开启从零开始记)。
 * 临时工作区的路径也一并清掉:它们本来就不该被保留(旧版本会误记进来,启动时顺手收拾)。
 * immediate:启动时索引一恢复就清理掉已经过期的残留条目。
 *
 * 必须等 settingsLoaded:启动时 settings 先是默认值(keepEmptyGroups=false),后端
 * GetConfig 异步回来才变成用户真正的设置。在那之前若照 false 清空,会把刚从 uistate
 * 读回的空分组全抹掉并写盘 → 重启后空分组消失(用户报的:「对话删空后没点移除分组,
 * 重启后该分组不见了」)。settingsLoaded / keepEmptyGroups 也在监视源里:设置加载完成
 * 或切换开关时立刻重新判定,不用等下一次对话变动。 */
watch(
  [liveProjectGroups, keptGroups, () => props.settingsLoaded, () => props.keepEmptyGroups],
  ([live, kept]) => {
    if (!props.settingsLoaded) return;
    if (!props.keepEmptyGroups) {
      if (kept.length) setKeptGroups(() => []);
      return;
    }
    const alive = new Set(live.map((g) => g.key));
    const next = kept.filter((g) => !alive.has(g.key) && !isTempWorkspace(g.path, props.workspaceRoot));
    if (next.length !== kept.length) setKeptGroups(() => next);
  },
  { immediate: true }
);

/* 移除空分组:立刻落盘(不等 useLocalStorage 的 400ms debounce 与 uiStore 的节流)——
 * 用户点完可能马上关软件。Vue 的 watch 是异步的(useLocalStorage 里的待写标记要等一轮
 * nextTick 才置上),所以先 nextTick 再冲刷。 */
const removeEmptyGroup = (g: ProjectGroup) => {
  setKeptGroups((prev) => prev.filter((x) => x.key !== g.key));
  void nextTick(() => flushPendingWrites());
};

const projectGroups = computed<ProjectGroup[]>(() => {
  const real: ProjectGroup[] = layoutStructure.value.groups.map((g) => ({
    key: g.key,
    title: g.title,
    path: g.path,
    temp: g.temp,
    items: g.ids.map((id) => convById.value.get(id)).filter((c): c is Conversation => !!c),
  }));
  if (props.keepEmptyGroups) {
    const have = new Set(real.map(g => g.key));
    for (const g of keptGroups.value) {
      if (!have.has(g.key)) real.push({ ...g, temp: false, items: [] });
    }
  }
  // 临时对话仍固定在前，保留的空项目与普通项目一起排序。
  const times = props.groupCreated ?? {};
  return real.sort((a, b) => Number(b.temp) - Number(a.temp)
    || compareWorkspaceKeys(a.key, b.key, times));
});

/** 分组模式下各项目组的折叠状态(存组 key,临时组统一用 '__temp');默认全部展开 */
const [collapsedGroups, setCollapsedGroups] = useLocalStorage<string[]>('wrc-collapsed-projects', []);

/** 已被用户点过「展开剩下的 N 个对话」的组 key(不持久化:重启后回到折叠态) */
const expandedGroups = ref<string[]>([]);

/** 空分组(保留的空分组,组内还没有对话)默认折叠,用户点开组头才展开(不持久化:重启后回到折叠态) */
const expandedEmptyGroups = ref<string[]>([]);

/** 组的稳定标识:真实文件夹取规范化路径,临时组用固定串(所有临时对话合并成一组) */
const groupKeyOf = (g: ProjectGroup) => g.key || '__temp';
/** 空分组:组内一条对话都没有(只可能是「保留的空分组」,真实组至少有一条对话) */
const isEmptyGroup = (g: ProjectGroup) => g.items.length === 0;
const isCollapsed = (g: ProjectGroup) =>
  isEmptyGroup(g)
    ? !expandedEmptyGroups.value.includes(groupKeyOf(g))
    : collapsedGroups.value.includes(groupKeyOf(g));
const toggleGroup = (g: ProjectGroup) => {
  const k = groupKeyOf(g);
  /* 空分组的折叠态单独记(默认折叠,反向存「已展开」):与主列表 collapsedGroups 的
   * 「默认展开」语义相反,混存会让同一份 uistate 里的 key 有两种含义 */
  if (isEmptyGroup(g)) {
    expandedEmptyGroups.value = expandedEmptyGroups.value.includes(k)
      ? expandedEmptyGroups.value.filter((x) => x !== k)
      : [...expandedEmptyGroups.value, k];
    return;
  }
  setCollapsedGroups((prev) => (prev.includes(k) ? prev.filter((x) => x !== k) : [...prev, k]));
  /* 整组收起(或再次张开)时清掉「已展开全部」:折叠效果在这一组重新张开后重新生效。
   * 用户明确不要「收起」按钮 —— 展开是一次性的,靠收整组才复位。 */
  expandedGroups.value = expandedGroups.value.filter((x) => x !== k);
};

const isExpanded = (g: ProjectGroup) => expandedGroups.value.includes(groupKeyOf(g));

/* 空分组的「已展开」只对当前仍存在的空分组有效:条目被清掉(组里又有对话 / 移除 / 关开关)
 * 就一并丢掉,否则这一组下次再被删空时会带着上回的展开态冒出来 */
watch(keptGroups, (kept) => {
  const keys = new Set(kept.map((g) => g.key));
  if (expandedEmptyGroups.value.some((k) => !keys.has(k))) {
    expandedEmptyGroups.value = expandedEmptyGroups.value.filter((k) => keys.has(k));
  }
});

/** 该组当前实际渲染的对话:未展开且超过上限时只给前 GROUP_FOLD_LIMIT 条 */
const foldedItems = (g: ProjectGroup): Conversation[] =>
  !isExpanded(g) && g.items.length > GROUP_FOLD_LIMIT ? g.items.slice(0, GROUP_FOLD_LIMIT) : g.items;

/** 折叠后藏起来的条数(0 = 不显示「展开」按钮) */
const hiddenCount = (g: ProjectGroup): number =>
  !isExpanded(g) && g.items.length > GROUP_FOLD_LIMIT ? g.items.length - GROUP_FOLD_LIMIT : 0;

const expandGroup = (g: ProjectGroup) => {
  const k = groupKeyOf(g);
  if (!expandedGroups.value.includes(k)) expandedGroups.value = [...expandedGroups.value, k];
};
</script>

<template>
  <aside class="w-[280px] flex-none bg-sidebar flex flex-col min-h-0" :style="style">
    <!-- 顶部操作区:打开文件夹 / 新建临时对话。
         高度锁 48px(h-12),底色与历史列表统一(--sidebar),不加分隔线:
         整块侧栏是一个平面,靠留白而不是线条划分。
         宽度分配:临时对话按钮按内容自适应(短标签,钉死当前大小),
         「打开文件夹」吃掉剩余空间(它是主入口,长文本也不至于挤压邻居) -->
    <div class="flex-none h-12 px-2 flex items-center gap-2">
      <button
        class="flex-1 min-w-0 flex items-center justify-center gap-1.5 h-8 rounded border border-border text-[13px] leading-none text-text transition-colors hover:bg-hover-overlay hover:border-status"
        title="打开文件夹(新工作区与新对话)"
        aria-label="打开文件夹"
        @click="onOpenFolder"
      >
        <FolderIcon class="shrink-0" />
        <span class="truncate">打开文件夹</span>
      </button>
      <button
        class="flex-none flex items-center justify-center gap-1.5 h-8 px-2.5 rounded border border-border text-[13px] leading-none text-text transition-colors hover:bg-hover-overlay hover:border-status"
        title="新建临时对话(应用自建的临时工作区)"
        @click="onNew"
      >
        <svg aria-hidden="true" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
          <path d="M4.3 16.7a9 9 0 1 1 3 3L3 21z" pathLength="60" stroke-dasharray="4 2" />
          <path d="M9 12h6m-3-3v6" />
        </svg>
        <span>临时对话</span>
      </button>
    </div>
    <!-- 标题栏:左侧文案随模式变化 —— 分组模式按工作区归类,标题就叫「工作区」;
         列表模式仍按时间平铺,沿用「历史对话」。右侧是「列表/分组」模式切换(单个图标按钮)。
         图标画的是**当前**模式:列表模式 → 带框列表(ListBoxIcon),分组模式 → 工作区卡片
         (WorkspaceBoardIcon,卡片框+内容行+底线);点击切到另一个模式。
         按钮尺寸/圆角/透明度与下方各分组标头右侧的「新建对话」图标按钮保持同一口径,避免右侧图标呼吸不一致 -->
    <div class="flex-none px-2 pt-2 pb-1 flex items-center justify-between gap-2">
      <span class="text-[12px] font-medium tracking-[0.02em] text-text-secondary select-none">{{
        mode === 'group' ? '工作区' : '历史对话'
      }}</span>
      <button
        class="flex-none w-5 h-5 rounded-xs flex items-center justify-center text-text-secondary opacity-55 transition-opacity hover:opacity-100 hover:bg-hover-overlay focus-visible:opacity-100"
        :title="mode === 'list' ? '当前:列表模式(按时间分组平铺),点击切换为分组模式' : '当前:分组模式(按项目归类),点击切换为列表模式'"
        :aria-label="mode === 'list' ? '切换为分组模式' : '切换为列表模式'"
        @click="onMode(mode === 'list' ? 'group' : 'list')"
      >
        <ListBoxIcon v-if="mode === 'list'" />
        <WorkspaceBoardIcon v-else />
      </button>
    </div>
    <nav class="flex-1 overflow-y-auto px-1.5 pt-1 pb-3 min-h-0 scroll">
      <div v-if="conversations.length === 0" class="px-3 py-6 text-center text-[13px] text-text-secondary">
        还没有对话,点上方新建吧
      </div>
      <!-- 置顶分区:两种展示模式共用,置顶的对话不再出现在下面的时间/项目分组里。
           标头骨架与分组模式的组头完全一致(同 px-0.5 + 16px 图标槽 + gap-1.5 + 12.5px 字号),
           于是图钉左沿与下方文件夹/闪电图标同一条竖线、文案左沿也与组标题同一条竖线;
           图标槽取 16px(偶数)而不是 15px:14px 的图钉在 15px 格里居中偏移 0.5px,整个图形落在半像素上,描边上下都被抗锯齿摊成半透明(图标发虚的典型成因)。
           置顶对话项的缩进**跟随模式**:分组模式下组内对话项是 pl-[20px](隶属某个项目),
           置顶项也要吃同样的缩进,否则它与下面的对话项左沿差 12px(曾被用户指出);
           列表模式没有项目缩进,置顶项就跟时间分组里的对话项一样用 pl-2。 -->
      <div v-if="pinnedConvs.length" class="mt-1.5">
        <div
          data-header="pinned"
          class="flex items-center gap-1.5 px-0.5 pt-0.5 pb-1 text-[12.5px] tracking-[0.02em] text-text-secondary"
        >
            <span class="shrink-0 w-4 h-4 grid place-items-center">
              <PinIcon class="pinned-head-icon" />
            </span>
          <span>置顶</span>
        </div>
        <SidebarConvItem
          v-for="c in pinnedConvs"
          :key="c.id"
          :conv="c"
          :active="c.id === activeId"
          :waiting="waitingIds?.has(c.id)"
          :done="doneIds?.has(c.id)"
          :indent="mode === 'group'"
          :on-select="onSelect"
          :on-delete="onDelete"
          :on-rename="onRename"
          :on-pin="onPin"
          :promotable="isTempConv(c)"
          :on-promote="onPromote"
        />
      </div>
      <!-- 列表模式:时间分组平铺 -->
      <template v-if="mode === 'list'">
        <div v-for="g in timeGroups" :key="g.name" class="mt-3.5 first:mt-1.5">
          <!-- 字号/行距与分组模式的组头统一(12.5px + pb-1),两种模式来回切时组头不跳字号。
               置顶也算独立分组，只有整个列表仅含「今天」时才省略标题。 -->
          <div
            v-if="g.name !== '今天' || timeGroups.length > 1 || pinnedConvs.length > 0"
            class="flex items-center justify-between px-2 pb-1 text-[12.5px] tracking-[0.02em] text-text-secondary"
          >
            <span>{{ g.name }}</span>
          </div>
          <SidebarHistoryPage v-for="(page, i) in g.pages" :key="i" :count="page.ids.length" :eager="page.eager">
            <SidebarConvItem
              v-for="c in pageItems(page.ids)"
              :key="c.id"
              :conv="c"
              :active="c.id === activeId"
              :waiting="waitingIds?.has(c.id)"
              :done="doneIds?.has(c.id)"
              :on-select="onSelect"
              :on-delete="onDelete"
              :on-rename="onRename"
              :on-pin="onPin"
              :promotable="isTempConv(c)"
              :on-promote="onPromote"
            />
          </SidebarHistoryPage>
        </div>
      </template>
      <!-- 分组模式:按项目(工作区)归类,临时对话组置顶;组可折叠 -->
      <template v-else>
        <div v-for="p in projectGroups" :key="groupKeyOf(p)" class="mt-3.5 first:mt-1.5">
          <!-- 左右内边距 px-0.5:nav 自身 px-1.5(6px) + 2px = 8px,与上方「工作区」标题行的
               px-2 完全一致 —— 组标题的文件夹图标左沿与「工作区」文案左沿同一条竖线,
               右侧「新建对话」按钮右沿与模式切换按钮右沿同一条竖线 -->
          <div class="proj-hdr flex items-center gap-1 px-0.5 pb-1">
            <button
              class="hdr-btn flex-1 min-w-0 flex items-center gap-1.5 py-0.5 rounded text-[12.5px] tracking-[0.02em] text-text-secondary transition-colors hover:text-text"
              :class="{ 'is-collapsed': isCollapsed(p) }"
              :title="p.path || '应用自建的临时工作区'"
              :aria-expanded="!isCollapsed(p)"
              @click.stop="toggleGroup(p)"
            >
              <!-- 折叠箭头与文件夹图标叠在同一格:默认只显示文件夹(与列表模式组头同宽的 16px 图标槽),
                   鼠标悬浮/键盘聚焦/已折叠时才换成箭头(折叠时箭头常显,提示「点这里能展开」),
                   这样组头不因为多一个箭头而整体右移 -->
              <span class="relative shrink-0 w-4 h-4 grid place-items-center">
                <ChevronDownIcon class="hdr-toggle" :class="isCollapsed(p) ? '-rotate-90' : ''" />
                <FolderIcon v-if="!p.temp" class="hdr-folder absolute inset-0 m-auto" />
                <SparkIcon v-else class="hdr-folder absolute inset-0 m-auto" />
              </span>
              <span class="truncate">{{ p.title }}</span>
            </button>
            <!-- 移除分组:只有「保留的空分组」(组里已没有对话)才有,紧贴在「新建对话」左侧。
                 平时不显示,鼠标悬浮在组头整行(或键盘聚焦)时才浮现,见 .proj-hdr .hdr-del -->
            <button
              v-if="!p.temp && p.items.length === 0"
              class="hdr-del flex-none w-5 h-5 rounded-xs flex items-center justify-center text-text-secondary transition-opacity hover:bg-hover-overlay"
              :title="`移除空分组「${p.title}」`"
              :aria-label="`移除空分组「${p.title}」`"
              @click.stop="removeEmptyGroup(p)"
            >
              <TrashIcon />
            </button>
            <!-- 新建对话:临时对话组走顶部的「临时对话」同一逻辑(每个临时对话自带独立工作区);
                 项目组则在组内某对话的工作区里新建;空分组没有对话可当来源,直接把组头路径传下去 -->
            <button
              class="hdr-new flex-none w-5 h-5 rounded-xs flex items-center justify-center text-text-secondary opacity-55 transition-opacity hover:opacity-100 hover:bg-hover-overlay focus-visible:opacity-100"
              :title="p.temp ? '新建临时对话(应用自建的临时工作区)' : `在「${p.title}」新建对话`"
              :aria-label="p.temp ? '新建临时对话' : `在「${p.title}」新建对话`"
              @click.stop="p.temp ? onNew() : onNewInProject(p.items[0]?.id || p.path)"
            >
              <ChatBubbleIcon v-if="p.temp" />
              <FolderPlusIcon v-else />
            </button>
          </div>
          <!-- 折叠后只藏内容,标头仍在(再次点击即可展开)。
               组内超过 GROUP_FOLD_LIMIT 条时只渲染前 5 条,其余交给下面那行「展开剩下的 N 个对话」。
               空分组展开后本来就是空的:不写任何占位文案(新建入口是组头的文件夹图标按钮) -->
          <div v-show="!isCollapsed(p)">
            <SidebarConvItem
              v-for="c in foldedItems(p)"
              :key="c.id"
              :conv="c"
              :active="c.id === activeId"
              :waiting="waitingIds?.has(c.id)"
              :done="doneIds?.has(c.id)"
              indent
              :on-select="onSelect"
              :on-delete="onDelete"
              :on-rename="onRename"
              :on-pin="onPin"
              :promotable="isTempConv(c)"
              :on-promote="onPromote"
            />
            <button
              v-if="hiddenCount(p) > 0"
              class="conv-more"
              :title="`展开「${p.title}」里其余的 ${hiddenCount(p)} 个对话`"
              @click.stop="expandGroup(p)"
            >
              <ChevronDownIcon class="shrink-0" />
              <span>展开剩下的 {{ hiddenCount(p) }} 个对话</span>
            </button>
          </div>
        </div>
      </template>
    </nav>
  </aside>
</template>

<style scoped>
/* 分组标头的「文件夹 ⇄ 折叠箭头」叠加:
 * 默认层叠显示文件夹(SparkIcon 用于临时对话组),图标本身只做弱化的前景提示;
 * 鼠标悬浮、键盘聚焦,或该组已折叠时,folder 隐去、箭头浮现 —— 折叠时箭头常显并转 -90°,
 * 用户不必先悬浮就知道能点开。transform 一并过渡,展开/折叠切换是平滑旋转而不是跳变。 */
/* 置顶分区标头的图钉:放大到 16px 与组头的文件夹/闪电图标同口径(同槽同尺寸才会同左沿、
 * 同高度,见 scripts/e2e-sidebar-header-align.mjs);描边宽度同步到 16px 档(有效 1.8px),
 * 否则按 14px 声明算的线宽放到 16px 上会偏细。 */
.pinned-head-icon {
  width: 16px;
  height: 16px;
  stroke-width: 2.25;
  opacity: 0.7;
}

.hdr-folder,
.hdr-toggle {
  transition: opacity 0.15s ease, transform 0.15s ease;
}
.hdr-folder {
  opacity: 0.7;
}
.hdr-toggle {
  opacity: 0;
}
.hdr-btn:hover .hdr-folder,
.hdr-btn:focus-visible .hdr-folder,
.hdr-btn.is-collapsed .hdr-folder {
  opacity: 0;
}
.hdr-btn:hover .hdr-toggle,
.hdr-btn:focus-visible .hdr-toggle,
.hdr-btn.is-collapsed .hdr-toggle {
  opacity: 0.75;
}

/* 「展开剩下的 N 个对话」:左内边距与组内对话项标题同一条竖线(indent 的 pl-[20px]),
 * 体量比对话项轻一档 —— 它是操作项,不是对话,不占卡片底色,只在 hover 时点亮 */
.conv-more {
  display: flex;
  align-items: center;
  gap: 5px;
  width: 100%;
  padding: 4px 10px 4px 20px;
  margin-bottom: 4px;
  border: none;
  border-radius: var(--ctrl-radius);
  background: transparent;
  color: var(--text-secondary);
  font-size: 12.5px;
  line-height: 1.4;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}
.conv-more:hover {
  background: var(--hover-overlay);
  color: var(--text);
}

/* 空分组的「移除分组」按钮:平时完全隐藏(留出位置不抖动),鼠标悬浮在组头整行
 * (.proj-hdr)或键盘聚焦它时才浮现 */
.proj-hdr .hdr-del {
  opacity: 0;
}
.proj-hdr:hover .hdr-del,
.proj-hdr .hdr-del:focus-visible {
  opacity: 1;
}
</style>
