<script setup lang="ts">
import { computed } from 'vue';
import type { CSSProperties } from 'vue';
import type { Conversation, HistoryMode } from '../types';
import { GROUP_ORDER } from '../types';
import { ChatBubbleIcon, FolderIcon, FolderPlusIcon, PinIcon, SparkIcon } from './icons';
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
</script>

<template>
  <aside class="w-[280px] flex-none bg-sidebar flex flex-col min-h-0" :style="style">
    <!-- 顶部操作区:打开文件夹 / 新建临时对话。
         高度锁 48px(h-12),底色取 --bg(与右侧对话区标题栏同一水平带),下边框收口:
         于是这条分隔线与侧栏历史列表(底色 --sidebar)明确分层,且与右侧标题栏下边框共线 -->
    <div
      class="flex-none h-12 px-2.5 flex items-center gap-2 border-b border-border"
      style="background: var(--bg)"
    >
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
        title="新建临时对话(应用自建的临时工作区)"
        @click="onNew"
      >
        <ChatBubbleIcon class="shrink-0" />
        <span>临时对话</span>
      </button>
    </div>
    <!-- 标题栏:左「历史对话」右「列表/分组」模式切换 -->
    <div class="flex-none px-2.5 pt-2.5 pb-1.5 flex items-center justify-between gap-2">
      <span class="text-[12px] font-medium tracking-[0.02em] text-text-secondary select-none">历史对话</span>
      <div
        class="flex-none flex items-center gap-0.5 p-0.5 rounded-[5px] bg-hover-overlay text-[11px] leading-none"
        role="group"
        aria-label="历史对话展示模式"
      >
        <button
          class="px-2 h-[20px] rounded-[3px] transition-colors"
          :class="
            mode === 'list'
              ? 'bg-active-bg text-text shadow-[0_1px_2px_rgba(0,0,0,0.18)]'
              : 'text-text-secondary hover:text-text hover:bg-hover-overlay'
          "
          title="列表模式:按时间分组平铺"
          :aria-pressed="mode === 'list'"
          @click="mode !== 'list' && onMode('list')"
        >
          列表
        </button>
        <button
          class="px-2 h-[20px] rounded-[3px] transition-colors"
          :class="
            mode === 'group'
              ? 'bg-active-bg text-text shadow-[0_1px_2px_rgba(0,0,0,0.18)]'
              : 'text-text-secondary hover:text-text hover:bg-hover-overlay'
          "
          title="分组模式:按打开的项目/文件夹归类"
          :aria-pressed="mode === 'group'"
          @click="mode !== 'group' && onMode('group')"
        >
          分组
        </button>
      </div>
    </div>
    <nav class="flex-1 overflow-y-auto px-2 pt-1 pb-3 min-h-0 scroll">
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
          <div class="flex items-center justify-between px-2 pb-1.5 text-[11px] tracking-[0.02em] text-text-secondary">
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
      <!-- 分组模式:按项目(工作区)归类,临时对话组置顶 -->
      <template v-else>
        <div v-for="p in projectGroups" :key="p.key || '__temp'" class="mt-3.5 first:mt-1.5">
          <div class="flex items-center justify-between gap-1 pl-2 pr-0.5 pb-1.5">
            <span class="flex items-center gap-1.5 min-w-0 text-[11px] tracking-[0.02em] text-text-secondary">
              <FolderIcon v-if="!p.temp" class="shrink-0 opacity-70" />
              <SparkIcon v-else class="shrink-0 opacity-70" />
              <span class="truncate" :title="p.path || '应用自建的临时工作区'">{{ p.title }}</span>
            </span>
            <!-- 在该项目的工作区里新建对话(临时对话组每个对话自带独立工作区,故不提供) -->
            <button
              v-if="!p.temp"
              class="flex-none w-5 h-5 rounded-[3px] flex items-center justify-center text-text-secondary opacity-55 transition-opacity hover:opacity-100 hover:bg-hover-overlay focus-visible:opacity-100"
              :title="`在「${p.title}」新建对话`"
              :aria-label="`在「${p.title}」新建对话`"
              @click.stop="onNewInProject(p.items[0].id)"
            >
              <FolderPlusIcon />
            </button>
          </div>
          <SidebarConvItem
            v-for="c in p.items"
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
        </div>
      </template>
    </nav>
  </aside>
</template>
