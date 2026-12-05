<script setup lang="ts">
import { computed, ref } from 'vue';
import type { CSSProperties } from 'vue';
import type { Conversation, HistoryMode } from '../types';
import { GROUP_ORDER } from '../types';
import { useLocalStorage } from '../composables/useLocalStorage';
import { ChatBubbleIcon, ChevronDownIcon, FolderIcon, FolderPlusIcon, LayersIcon, ListIcon, PinIcon, SparkIcon } from './icons';
import SidebarConvItem from './SidebarConvItem.vue';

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
  style?: CSSProperties;
  onOpenFolder: () => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
  /** 重命名对话(id, 新标题) */
  onRename: (id: string, title: string) => void;
  /** 置顶 / 取消置顶 */
  onPin: (id: string) => void;
  onMode: (m: HistoryMode) => void;
  /** 在指定对话所在的工作区里新建一个对话(传组内任一对话 id 即可) */
  onNewInProject: (convId: string) => void;
}>();

/** 路径最后一段(兼容 \ 与 /),作为项目名 */
const baseName = (p: string) => {
  const parts = p.split(/[\\/]+/).filter(Boolean);
  return parts.length ? parts[parts.length - 1] : p;
};

/** 统一成「小写 + 反斜杠 + 去尾分隔符」,便于前缀比较(Windows 路径大小写不敏感) */
const normPath = (p: string) => p.trim().replace(/\//g, '\\').replace(/\\+$/, '').toLowerCase();

/** 列表模式:按时间分组顺序预分组,只保留有内容的组(避免模板里重复 filter)。
 *  置顶的对话不进时间分组 —— 它们在顶部单独一个「置顶」分区里。 */
const timeGroups = computed(() =>
  GROUP_ORDER.map((g) => ({ name: g, items: props.conversations.filter((c) => !c.pinned && c.group === g) })).filter(
    (x) => x.items.length > 0
  )
);

/** 置顶的对话(两种展示模式都在列表顶部单独成区,不再出现在时间/项目分组里) */
const pinnedConvs = computed(() => props.conversations.filter((c) => c.pinned));
/** 未置顶的对话(时间分组与项目分组的输入) */
const unpinnedConvs = computed(() => props.conversations.filter((c) => !c.pinned));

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

/** 分组模式:按对话的工作区归类成「项目」。
 *  - 工作区为空或落在临时工作区根目录下的 → 合并为一组「临时对话」;
 *  - 其余(用户在「打开文件夹」里选的真实文件夹)→ 一个文件夹一组,组名为文件夹名。
 *  临时组固定置顶,其它组按组内最新对话在列表中的次序排(列表本身是新→旧)。 */
const projectGroups = computed<ProjectGroup[]>(() => {
  const root = props.workspaceRoot ? normPath(props.workspaceRoot) : '';
  const list = unpinnedConvs.value;
  const map = new Map<string, ProjectGroup>();
  for (const c of list) {
    const ws = (c.workspace || '').trim();
    const key = normPath(ws);
    const temp = !ws || (!!root && (key === root || key.startsWith(root + '\\')));
    const groupKey = temp ? '' : key;
    let g = map.get(groupKey);
    if (!g) {
      g = { key: groupKey, title: temp ? '临时对话' : baseName(ws), path: temp ? '' : ws, temp, items: [] };
      map.set(groupKey, g);
    }
    g.items.push(c);
  }
  const order = new Map(list.map((c, i) => [c.id, i]));
  return [...map.values()].sort((a, b) => {
    if (a.temp !== b.temp) return a.temp ? -1 : 1;
    return (order.get(a.items[0].id) ?? 0) - (order.get(b.items[0].id) ?? 0);
  });
});

/** 分组模式下各项目组的折叠状态(存组 key,临时组统一用 '__temp');默认全部展开 */
const [collapsedGroups, setCollapsedGroups] = useLocalStorage<string[]>('wrc-collapsed-projects', []);

/** 组的稳定标识:真实文件夹取规范化路径,临时组用固定串(所有临时对话合并成一组) */
const groupKeyOf = (g: ProjectGroup) => g.key || '__temp';
const isCollapsed = (g: ProjectGroup) => collapsedGroups.value.includes(groupKeyOf(g));
const toggleGroup = (g: ProjectGroup) => {
  const k = groupKeyOf(g);
  setCollapsedGroups((prev) => (prev.includes(k) ? prev.filter((x) => x !== k) : [...prev, k]));
};

/* ---------- 项目分区的对话条数上限 ----------
 * 一个项目攒了几十个对话时,分组模式会被它整条占满,别的项目全被挤到滚动区外。
 * 规则:展开态默认只列最近的 5 个,其余折成一行「展开其余 N 个」,点开看全部、可再收起。
 * 两种例外都算「展开」,不需要用户额外点:
 *   - 手动点过展开(展开状态不持久化,重启后回到默认的 5 条);
 *   - 当前选中的对话就在这组的折叠区里 —— 否则用户切进去后会看不到自己在看哪个对话。 */
const GROUP_PREVIEW_LIMIT = 5;

/** 手动展开过的组 key(存 groupKeyOf 的结果) */
const expandedGroups = ref<string[]>([]);

/** 该组内是否藏着当前选中的对话(只看折叠区:落在前 5 条里的不需要额外展开) */
const holdsActive = (g: ProjectGroup) =>
  g.items.length > GROUP_PREVIEW_LIMIT && g.items.slice(GROUP_PREVIEW_LIMIT).some((c) => c.id === props.activeId);
/** 是否显示全部对话 */
const isExpanded = (g: ProjectGroup) => expandedGroups.value.includes(groupKeyOf(g)) || holdsActive(g);
/** 实际渲染的对话项 */
const visibleItems = (g: ProjectGroup) => (isExpanded(g) ? g.items : g.items.slice(0, GROUP_PREVIEW_LIMIT));
/** 被折叠起来的条数(0 = 无需展开按钮) */
const foldedCount = (g: ProjectGroup) => Math.max(0, g.items.length - GROUP_PREVIEW_LIMIT);
const toggleExpand = (g: ProjectGroup) => {
  const k = groupKeyOf(g);
  expandedGroups.value = expandedGroups.value.includes(k)
    ? expandedGroups.value.filter((x) => x !== k)
    : [...expandedGroups.value, k];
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
        <ChatBubbleIcon class="shrink-0" />
        <span>临时对话</span>
      </button>
    </div>
    <!-- 标题栏:左侧文案随模式变化 —— 分组模式按工作区归类,标题就叫「工作区」;
         列表模式仍按时间平铺,沿用「历史对话」。右侧是「列表/分组」模式切换(单个图标按钮)。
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
        <ListIcon v-if="mode === 'list'" />
        <LayersIcon v-else />
      </button>
    </div>
    <nav class="flex-1 overflow-y-auto px-1.5 pt-1 pb-3 min-h-0 scroll">
      <div v-if="conversations.length === 0" class="px-3 py-6 text-center text-[13px] text-text-secondary">
        还没有对话,点上方新建吧
      </div>
      <!-- 置顶分区:两种展示模式共用,置顶的对话不再出现在下面的时间/项目分组里 -->
      <div v-if="pinnedConvs.length" class="mt-1.5">
        <div class="flex items-center gap-1.5 px-2 pb-1.5 text-[11px] tracking-[0.02em] text-text-secondary">
          <PinIcon class="shrink-0 opacity-70" />
          <span>置顶</span>
        </div>
        <SidebarConvItem
          v-for="c in pinnedConvs"
          :key="c.id"
          :conv="c"
          :active="c.id === activeId"
          :waiting="waitingIds?.has(c.id)"
          :done="doneIds?.has(c.id)"
          :on-select="onSelect"
          :on-delete="onDelete"
          :on-rename="onRename"
          :on-pin="onPin"
        />
      </div>
      <!-- 列表模式:时间分组平铺 -->
      <template v-if="mode === 'list'">
        <div v-for="g in timeGroups" :key="g.name" class="mt-3.5 first:mt-1.5">
          <!-- 字号/行距与分组模式的组头统一(12.5px + pb-1),两种模式来回切时组头不跳字号 -->
          <div class="flex items-center justify-between px-2 pb-1 text-[12.5px] tracking-[0.02em] text-text-secondary">
            <span>{{ g.name }}</span>
          </div>
          <SidebarConvItem
            v-for="c in g.items"
            :key="c.id"
            :conv="c"
            :active="c.id === activeId"
            :waiting="waitingIds?.has(c.id)"
            :done="doneIds?.has(c.id)"
            :on-select="onSelect"
            :on-delete="onDelete"
            :on-rename="onRename"
            :on-pin="onPin"
          />
        </div>
      </template>
      <!-- 分组模式:按项目(工作区)归类,临时对话组置顶;组可折叠。
           外层 TransitionGroup 负责 FLIP:新建对话会让某个项目整体跳到最前,
           其余组平滑位移让开 —— 直接重排会让人以为对话凭空消失了。 -->
      <template v-else>
        <TransitionGroup tag="div" name="proj" class="proj-list">
          <div v-for="p in projectGroups" :key="groupKeyOf(p)" class="mt-3.5 first:mt-1.5">
            <!-- 左右内边距 px-0.5:nav 自身 px-1.5(6px) + 2px = 8px,与上方「工作区」标题行的
                 px-2 完全一致 —— 组标题的文件夹图标左沿与「工作区」文案左沿同一条竖线,
                 右侧「新建对话」按钮右沿与模式切换按钮右沿同一条竖线 -->
            <div class="flex items-center gap-1 px-0.5 pb-1">
              <button
                class="hdr-btn flex-1 min-w-0 flex items-center gap-1.5 py-0.5 rounded text-[12.5px] tracking-[0.02em] text-text-secondary transition-colors hover:text-text"
                :class="{ 'is-collapsed': isCollapsed(p) }"
                :title="p.path || '应用自建的临时工作区'"
                :aria-expanded="!isCollapsed(p)"
                @click.stop="toggleGroup(p)"
              >
                <!-- 折叠箭头与文件夹图标叠在同一格:默认只显示文件夹(与列表模式组头同宽的 15px 图标),
                     鼠标悬浮/键盘聚焦/已折叠时才换成箭头(折叠时箭头常显,提示「点这里能展开」),
                     这样组头不因为多一个箭头而整体右移 -->
                <span class="relative shrink-0 w-[15px] h-[15px] grid place-items-center">
                  <ChevronDownIcon class="hdr-toggle w-3 h-3" :class="isCollapsed(p) ? '-rotate-90' : ''" />
                  <FolderIcon v-if="!p.temp" class="hdr-folder absolute inset-0 m-auto" />
                  <SparkIcon v-else class="hdr-folder absolute inset-0 m-auto" />
                </span>
                <span class="truncate">{{ p.title }}</span>
              </button>
              <!-- 新建对话:临时对话组走顶部的「临时对话」同一逻辑(每个临时对话自带独立工作区);
                   项目组则在组内某对话的工作区里新建 -->
              <button
                class="flex-none w-5 h-5 rounded-xs flex items-center justify-center text-text-secondary opacity-55 transition-opacity hover:opacity-100 hover:bg-hover-overlay focus-visible:opacity-100"
                :title="p.temp ? '新建临时对话(应用自建的临时工作区)' : `在「${p.title}」新建对话`"
                :aria-label="p.temp ? '新建临时对话' : `在「${p.title}」新建对话`"
                @click.stop="p.temp ? onNew() : onNewInProject(p.items[0].id)"
              >
                <ChatBubbleIcon v-if="p.temp" />
                <FolderPlusIcon v-else />
              </button>
            </div>
            <!-- 折叠后只藏内容,标头仍在(再次点击即可展开) -->
            <div v-show="!isCollapsed(p)">
              <!-- 组内也走 TransitionGroup:新对话插到组头时,下面的对话下移让位、新项淡入 -->
              <TransitionGroup tag="div" name="conv" class="conv-list">
                <SidebarConvItem
                  v-for="c in visibleItems(p)"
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
                />
              </TransitionGroup>
              <!-- 超出 5 条的折叠成这一行:左沿与组内对话标题对齐(卡片 pl-[20px]) -->
              <button
                v-if="!isExpanded(p) && foldedCount(p) > 0"
                class="mt-0.5 ml-[20px] h-6 flex items-center gap-1 pr-2 rounded text-[12px] leading-none text-text-secondary transition-colors hover:text-text"
                :aria-label="`展开「${p.title}」其余 ${foldedCount(p)} 个对话`"
                @click.stop="toggleExpand(p)"
              >
                <ChevronDownIcon class="w-3 h-3" />
                <span>展开其余 {{ foldedCount(p) }} 个</span>
              </button>
              <!-- 收起只在「手点过展开」时出现:选中对话落在折叠区导致的自动展开不给收起,
                   否则点了没反应(那一瞬间该组仍被选中项强制展开) -->
              <button
                v-else-if="expandedGroups.includes(groupKeyOf(p))"
                class="mt-0.5 ml-[20px] h-6 flex items-center gap-1 pr-2 rounded text-[12px] leading-none text-text-secondary transition-colors hover:text-text"
                :aria-label="`收起「${p.title}」的对话列表`"
                @click.stop="toggleExpand(p)"
              >
                <ChevronDownIcon class="w-3 h-3 rotate-180" />
                <span>收起</span>
              </button>
            </div>
          </div>
        </TransitionGroup>
      </template>
    </nav>
  </aside>
</template>

<style scoped>
/* 分组标头的「文件夹 ⇄ 折叠箭头」叠加:
 * 默认层叠显示文件夹(SparkIcon 用于临时对话组),图标本身只做弱化的前景提示;
 * 鼠标悬浮、键盘聚焦,或该组已折叠时,folder 隐去、箭头浮现 —— 折叠时箭头常显并转 -90°,
 * 用户不必先悬浮就知道能点开。transform 一并过渡,展开/折叠切换是平滑旋转而不是跳变。 */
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

/* ---------- 重排动画(FLIP) ----------
 * 项目分区是按「组内最新对话」排的,所以新建一个对话会让它所属项目整体跳到最前。
 * 没有过渡时这是瞬移,用户会以为那堆对话凭空消失、不知道跑哪去了。
 * TransitionGroup 在列表更新后先记位置、再反向补偿位移,于是读起来是「让位/归位」:
 * - .proj-move / .conv-move 负责已有元素的位置变化;
 * - .conv-enter-* 只给新插入的对话项做淡入 + 轻微下滑,新项不会突兀地「砸」进列表;
 * - 删除/折叠收起不做离场动画(元素立即移除),否则旧位置会留白把下面的项挤住一瞬。
 * 缓动取「起步快、收尾慢」,300ms 与组件里其它 hover 过渡不在一个量级,能被察觉到但不拖沓。 */
.proj-move,
.conv-move {
  transition: transform 0.3s cubic-bezier(0.22, 0.61, 0.36, 1);
}
.conv-enter-active {
  transition: opacity 0.2s ease, transform 0.2s ease;
}
.conv-enter-from {
  opacity: 0;
  transform: translateY(-6px);
}
/* 用户要求减少动效时直接跳变(位移保留 0s 过渡,让 FLIP 的即时归位仍然成立) */
@media (prefers-reduced-motion: reduce) {
  .proj-move,
  .conv-move,
  .conv-enter-active {
    transition-duration: 0.001s;
  }
}
</style>
