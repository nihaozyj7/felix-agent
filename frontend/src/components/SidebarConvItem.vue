<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import type { Conversation } from '../types';
import { closeConvMenu, convMenuTarget, openConvMenu } from '../utils/convMenu';
import { formatClock, formatDuration, replyElapsedMs } from '../utils/duration';
import { EditIcon, FolderIcon, PinIcon, TrashIcon, XSmallIcon } from './icons';

/**
 * 历史栏里的单个对话项(列表模式与分组模式共用)。
 *
 * 状态表达:
 * - 运行中(消息在流式接收/打字机播放中):左侧流动光条 + 时间前呼吸圆点;
 * - 等待你操作(工具授权确认 / ask_user 表单待回答):琥珀色呼吸竖条 + 琥珀圆点,
 *   语义优先于运行中(卡在等你比"自己在跑"更需要被注意到);
 * - 任务已完成而你还没查看:绿色静态竖条 + 绿色实心圆点(不呼吸:已经结束的事不该抢注意力)。
 *   优先级最低——正在跑或等你操作时都不显示。
 */
const props = defineProps<{
  conv: Conversation;
  active: boolean;
  /** 是否在等待用户操作(工具授权确认 / ask_user 表单待回答) */
  waiting?: boolean;
  /** 任务已完成、用户尚未查看(App 侧在对话正常结束后标记,切到该对话即清除) */
  done?: boolean;
  /** 组内缩进(分组模式下表示隶属某个工作区项目) */
  indent?: boolean;
  onSelect: (id: string) => void;
  onDelete: (id: string) => void;
  /** 重命名对话(id, 新标题) */
  onRename: (id: string, title: string) => void;
  /** 置顶 / 取消置顶 */
  onPin: (id: string) => void;
  /** 该对话是临时对话时的「转为永久对话」入口(永久对话不显示该菜单项) */
  promotable?: boolean;
  /** 转为永久对话(id) */
  onPromote: (id: string) => void;
}>();

/** 该对话是否有流式回复在进行(接收或打字机播放中)→ 左侧流动光条 + 时间前呼吸圆点 */
const streamingMsg = computed(() => props.conv.messages?.find((m) => m.streaming) || null);
const running = computed(() => !!streamingMsg.value);
/** 等待态优先于运行态 */
const waiting = computed(() => !!props.waiting);
/** 完成标识:仅在既没在跑、也没等你操作时显示 */
const doneMark = computed(() => !!props.done && !waiting.value && !running.value);
/** 时间前圆点的状态类(空串 = 不显示圆点) */
const dotClass = computed(() => (waiting.value ? 'wait' : running.value ? 'run' : doneMark.value ? 'done' : ''));

/* ---------- 右侧时间:执行中显示本轮已消耗时长,结束后回到对话时间 ----------
 * 用户在列表里就能看到「这一轮跑了多久」,不必点进去。
 * 口径与气泡右下角完全一致(replyElapsedMs):已定格的 elapsedMs + 本次 startedAt 至今,
 * 且数据源是消息自带的 startedAt —— 列表重渲染/组件重挂不会让计时归零。
 * 计时器只在有流式消息时存在,结束(或被中断)即停,不给整列表留常驻 rAF/interval。 */
const elapsedMs = ref(0);
let elapsedTimer: number | undefined;

const tickElapsed = () => {
  elapsedMs.value = streamingMsg.value ? replyElapsedMs(streamingMsg.value) : 0;
};

const stopElapsed = () => {
  if (elapsedTimer !== undefined) {
    window.clearInterval(elapsedTimer);
    elapsedTimer = undefined;
  }
};

watch(
  streamingMsg,
  (m) => {
    if (!m) {
      stopElapsed();
      tickElapsed();
      return;
    }
    tickElapsed();
    if (elapsedTimer === undefined) elapsedTimer = window.setInterval(tickElapsed, 1000);
  },
  { immediate: true }
);

onBeforeUnmount(stopElapsed);

/** 对话在列表里显示的时刻:优先取**最后一条消息自带的时间**——它是这段对话最后一次
 *  有动静的真实时刻。快照里的 conv.time 只作兜底(空对话、老数据)。
 *  这样做的原因:快照 Time 曾经每次保存都写「写盘瞬间」,前端启动时又会把所有对话
 *  各保存一次,于是旧数据的 conv.time 可能被刷成同一个开机时刻;消息自带的时间不受
 *  这个污染影响,显示层据此即可自愈。 */
const convTimeText = computed(() => {
  const msgs = props.conv.messages || [];
  for (let i = msgs.length - 1; i >= 0; i--) {
    const t = msgs[i]?.time;
    if (typeof t === 'string' && /^\d{2}:\d{2}$/.test(t)) return t;
  }
  return props.conv.time;
});

/** 右侧时间文本:执行中「mm:ss」实时走,否则显示对话时间 */
const timeText = computed(() => (running.value ? formatClock(elapsedMs.value) : convTimeText.value));
/** 悬停提示:执行中说清这串数字是耗时,避免被当成时刻 */
const timeHint = computed(() => (running.value ? `本次已执行 ${formatDuration(elapsedMs.value, true)}` : ''));

/* ---------- 标题溢出:悬停时横向滚动 ----------
 * 标题不再用省略号截断,而是整段滚完:悬停到标题上时测一次溢出距离,
 * 按匀速算出单程时长,交给 CSS 关键帧做「滚到尾 → 停 → 回来 → 停」的往返。
 * 没有溢出(或几乎没溢出)就什么都不做,鼠标离开立刻回到开头。 */
const titleRef = ref<HTMLElement | null>(null);
const titleScrolling = ref(false);
/** 需要平移的距离(px)与整个往返周期时长(ms) */
const titleShift = ref(0);
const titleDuration = ref(0);

/** 滚动速度:px/ms(约 50px/s,眼睛能跟上又不磨人) */
const TITLE_SCROLL_SPEED = 0.05;

const titleScrollStyle = computed(() => ({
  '--marquee-shift': `-${titleShift.value}px`,
  '--marquee-dur': `${titleDuration.value}ms`,
}));

/** 悬停:测量溢出并开始滚动 */
const startTitleScroll = () => {
  const el = titleRef.value;
  if (!el) return;
  const dist = el.scrollWidth - el.clientWidth;
  if (dist <= 2) {
    titleScrolling.value = false;
    return;
  }
  titleShift.value = dist;
  /* 关键帧里行进段占总时长的 32%(见样式里的 conv-title-marquee),据此反推总时长 */
  titleDuration.value = Math.round(Math.max(1600, dist / TITLE_SCROLL_SPEED / 0.32));
  titleScrolling.value = true;
};

const stopTitleScroll = () => {
  titleScrolling.value = false;
};

/* ---------- 重命名:标题原地变成输入框 ----------
 * Enter 或失焦提交,Esc 取消;提交走 onRename,会话层把 titleEdited 置位,
 * 之后首条消息的自动标题生成不会覆盖用户改过的名字。 */
const renaming = ref(false);
const renameDraft = ref('');
const renameInput = ref<HTMLInputElement | null>(null);

const startRename = async () => {
  if (renaming.value) return;
  renameDraft.value = props.conv.title;
  renaming.value = true;
  await nextTick();
  renameInput.value?.focus();
  renameInput.value?.select();
};

const commitRename = () => {
  if (!renaming.value) return;
  const t = renameDraft.value.trim();
  renaming.value = false;
  if (t && t !== props.conv.title) props.onRename(props.conv.id, t);
};

const cancelRename = () => {
  renaming.value = false;
};

/* ---------- 右键菜单(转为永久对话 / 置顶 / 重命名 / 删除) ----------
 * 菜单 Teleport 到 body 并用 fixed 定位在鼠标处,避免被历史栏的滚动容器裁剪。
 * 菜单状态是**全局单例**(utils/convMenu):同一时刻只允许一份菜单存在——每个对话项各存
 * 一份时,右键另一项会叠出两份(被右键那项的 @contextmenu.stop 挡住了旧菜单的「点别处
 * 关闭」),叠着的菜单点不掉、再右键又像「闪一下打不开」。
 * 菜单里点「重命名」直接进原地编辑。「转为永久对话」只在临时对话上出现(promotable)。 */
const menuOpen = computed(() => convMenuTarget.value?.id === props.conv.id);

const menuRef = ref<HTMLElement | null>(null);
const menuLeft = ref(0);
const menuTop = ref(0);
/** 尺寸量好之前先隐藏,避免菜单在旧坐标上闪一帧 */
const menuPlaced = ref(false);
/** 菜单与视口边缘的最小留白 */
const MENU_EDGE = 6;

/** 先落在鼠标坐标,再按实测尺寸把菜单收进视口(贴窗口右/下边弹出也不会被裁) */
const placeMenu = async () => {
  const t = convMenuTarget.value;
  if (!t || t.id !== props.conv.id) return;
  menuPlaced.value = false;
  menuLeft.value = t.x;
  menuTop.value = t.y;
  await nextTick();
  const el = menuRef.value;
  if (!el) return;
  const maxLeft = Math.max(MENU_EDGE, window.innerWidth - el.offsetWidth - MENU_EDGE);
  const maxTop = Math.max(MENU_EDGE, window.innerHeight - el.offsetHeight - MENU_EDGE);
  menuLeft.value = Math.min(Math.max(t.x, MENU_EDGE), maxLeft);
  menuTop.value = Math.min(Math.max(t.y, MENU_EDGE), maxTop);
  menuPlaced.value = true;
};

/* watch 整个 target 而不是 menuOpen:同一项上再右键一次,id 没变但坐标变了,也要重新定位 */
watch(
  () => convMenuTarget.value,
  (t) => {
    if (t && t.id === props.conv.id) void placeMenu();
    else menuPlaced.value = false;
  }
);

const openMenu = (e: MouseEvent) => {
  e.preventDefault();
  /* 旧菜单不用自己关:单例状态一覆盖,旧的那份就随渲染消失 */
  openConvMenu(props.conv.id, e.clientX, e.clientY);
};

/** 菜单动作:先关菜单再执行(重命名要在标题位置显现输入框) */
const menuAction = (act: 'promote' | 'pin' | 'rename' | 'delete') => {
  closeConvMenu();
  if (act === 'promote') props.onPromote(props.conv.id);
  else if (act === 'pin') props.onPin(props.conv.id);
  else if (act === 'delete') props.onDelete(props.conv.id);
  else void startRename();
};

/* 菜单开着时该项被卸载(转组/折叠/删除)要把单例状态一并清掉,别留悬空 target */
onBeforeUnmount(() => {
  if (convMenuTarget.value?.id === props.conv.id) closeConvMenu();
});
</script>

<template>
  <div
    class="conv-item edge-bar group relative flex flex-col gap-1 w-full text-left pr-2.5 py-2 mb-1 rounded-ctrl font-bubble transition-colors cursor-pointer"
    :class="[
      active ? 'conv-active' : 'hover:bg-hover-overlay',
      waiting ? 'conv-waiting' : running ? 'conv-running' : doneMark ? 'conv-done' : '',
      /* 左内边距:与上方分组标头的左沿(px-2 = 8px)对齐。左侧色条是 .edge-bar 的伪元素,
         不占布局,所以内边距就是「文字到卡片左沿」的距离(色条压在其中的 2px 里)。
         分组模式隶属项目时留一段缩进,但比标头图标往后只一点 */
      indent ? 'pl-[20px]' : 'pl-2',
    ]"
    role="button"
    tabindex="0"
    @click="onSelect(conv.id)"
    @keydown.enter.prevent="onSelect(conv.id)"
    @keydown.space.prevent="onSelect(conv.id)"
    @contextmenu.prevent.stop="openMenu"
  >
    <!-- 运行中:左侧流动光条(表达持续进行中) -->
    <span v-if="running && !waiting" class="conv-run-bar" title="正在生成" aria-hidden="true" />
    <!-- 等待用户操作:琥珀色呼吸竖条(表达卡在等你) -->
    <span v-if="waiting" class="conv-wait-bar" title="等待你的操作" aria-hidden="true" />
    <!-- 任务已完成:绿色静态竖条(已经结束,只做记号不抢注意力) -->
    <span v-if="doneMark" class="conv-done-bar" title="任务已完成" aria-hidden="true" />
    <!-- 标题与时间同一行:标题占满剩余宽度(flex-1 + min-w-0),时间贴右对齐。
         两者间距取约一个字宽(10px),不再给时间留右侧空位(hover 出现的操作按钮由
         绝对定位那一层盖上去,不占布局)。
         标题溢出时不显示省略号:悬停时整段横向滚动,把剩下的标题内容看完。 -->
    <div class="flex items-center gap-[10px] w-full min-w-0">
      <!-- 重命名:原地变输入框(Enter/失焦提交,Esc 取消) -->
      <input
        v-if="renaming"
        ref="renameInput"
        v-model="renameDraft"
        class="conv-rename flex-1 min-w-0 text-[13px] font-medium leading-[1.4] bg-transparent text-text outline-none"
        maxlength="120"
        aria-label="重命名对话"
        @click.stop
        @dblclick.stop
        @keydown.stop
        @keydown.enter.prevent="commitRename"
        @keydown.esc.prevent="cancelRename"
        @blur="commitRename"
      />
      <span
        v-else
        ref="titleRef"
        class="conv-title flex-1 min-w-0 text-[13px] font-medium leading-[1.4] whitespace-nowrap overflow-hidden"
        :title="conv.title"
        @mouseenter="startTitleScroll"
        @mouseleave="stopTitleScroll"
        @dblclick.stop="startRename"
      >
        <span class="conv-title-inner" :class="{ scrolling: titleScrolling }" :style="titleScrollStyle">{{ conv.title }}</span>
      </span>
      <span
        class="flex-none flex items-center gap-1.5 text-[10px] tracking-[0.01em] text-text-secondary whitespace-nowrap tabular-nums transition-opacity group-hover:opacity-0"
        :title="timeHint"
      >
        <span class="conv-status-dot" :class="dotClass" aria-hidden="true" />
        {{ timeText }}
      </span>
    </div>
    <!-- 悬停操作区:hover 时盖在时间位置上(时间已淡出),重命名中不显示 -->
    <div
      v-if="!renaming"
      class="absolute right-1 top-1/2 -translate-y-1/2 flex items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity"
    >
      <!-- 置顶 / 取消置顶(已置顶时图钉用状态色点亮) -->
      <button
        class="conv-act"
        :class="conv.pinned ? 'text-status' : ''"
        :title="conv.pinned ? '取消置顶' : '置顶对话'"
        :aria-label="conv.pinned ? '取消置顶' : '置顶对话'"
        @click.stop="onPin(conv.id)"
      >
        <PinIcon />
      </button>
      <button class="conv-act conv-act-danger" title="删除对话" aria-label="删除对话" @click.stop="onDelete(conv.id)">
        <XSmallIcon />
      </button>
    </div>

    <!-- 右键菜单:转为永久对话 / 置顶 / 重命名 / 删除(Teleport 到 body,避免被滚动容器裁剪) -->
    <Teleport to="body">
      <div
        v-if="menuOpen"
        ref="menuRef"
        class="conv-menu"
        :style="{ left: menuLeft + 'px', top: menuTop + 'px', visibility: menuPlaced ? 'visible' : 'hidden' }"
        role="menu"
        @click.stop
        @contextmenu.prevent.stop
      >
        <button v-if="promotable" class="conv-menu-item" role="menuitem" @click="menuAction('promote')">
          <FolderIcon />
          <span>转为永久对话</span>
        </button>
        <button class="conv-menu-item" role="menuitem" @click="menuAction('pin')">
          <PinIcon />
          <span>{{ conv.pinned ? '取消置顶' : '置顶' }}</span>
        </button>
        <button class="conv-menu-item" role="menuitem" @click="menuAction('rename')">
          <EditIcon />
          <span>重命名</span>
        </button>
        <div class="conv-menu-sep" aria-hidden="true" />
        <button class="conv-menu-item conv-menu-danger" role="menuitem" @click="menuAction('delete')">
          <TrashIcon />
          <span>删除</span>
        </button>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
/* 左侧色条(.edge-bar 的伪元素,不用 border-left:圆角卡片上边框会跟着圆角弯成半圆):
 * 未选中时透明 —— 不占布局,所以选中前后文字不位移;
 * 宽度固定 2px,与下面三种状态竖条(运行中/等待/已完成)同一位置、同一宽度,叠放时不会错位。
 * 状态竖条(真实子元素)绘制在伪元素之上,于是「选中 + 运行中」时看到的是状态色。 */
.conv-item {
  --edge-w: 2px;
  --edge-color: transparent;
  /* 会话项圆角是控件档(8px),色条两端的内缩必须 ≥ 半径,否则端点落在弧线里 */
  --edge-inset: 8px;
}
.conv-item.conv-active {
  --edge-color: var(--active-border);
}

/* 运行中对话项:左侧「流动光条」+ 时间前呼吸圆点。
 * 光条:2px 竖条压在对话项预留的左边缘(border-l-2 的位置),底色是低饱和状态色,
 *       一段更亮的光带自上而下匀速流过 —— 读作"正在进行中",余光也能注意到;
 * 圆点:6px,--status 色,与执行步骤进行中点(.step-meta .dot.running)同色,
 *       脉冲同源(缩放 + 淡出,同 .ask-wait-dot / .stream-cursor)。
 * 颜色全部取自主题变量(--status),深浅主题自动适配,不写死颜色。 */
.conv-running {
  position: relative;
}
.conv-run-bar {
  position: absolute;
  left: 0;
  /* 上下各让出卡片圆角(r8)的弯曲区:竖条两端正好落在卡片左侧的直边上。
   * 圆角半径为 8px 时,左边缘的直边从 y=8px 才开始,内缩不到 8px 的两端会落在弧线里,
   * 视觉上像竖条探到卡片圆角外面去了。
   * 原来 top/bottom 为 0 会跨进圆角弧线,视觉上像被圆角削掉一截、不直 */
  top: 8px;
  bottom: 8px;
  width: 2px;
  border-radius: 999px;
  overflow: hidden;
  background: color-mix(in srgb, var(--status) 32%, transparent);
  pointer-events: none;
}
/* 流动光带:高度略小于竖条、两端透明(进出都不生硬);linear 保证匀速无停顿 */
.conv-run-bar::after {
  content: "";
  position: absolute;
  left: 0;
  right: 0;
  top: 0;
  height: 45%;
  background: linear-gradient(to bottom, transparent, var(--status) 60%, transparent);
  animation: run-sweep 1.5s linear infinite;
}
@keyframes run-sweep {
  from {
    transform: translateY(-100%);
  }
  to {
    transform: translateY(222%);
  }
}
/* 时间前的状态圆点:空闲/运行中/等待操作共用同一占位(空闲时透明),
 * 避免状态来去时时间文字左右跳动 */
.conv-status-dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  opacity: 0;
}
.conv-status-dot.run {
  background: var(--status);
  animation: conv-breathe 1.2s ease-in-out infinite;
}
/* 圆点呼吸:缩放 + 透明度,与工具授权条/表单面板的等待点同参数 */
@keyframes conv-breathe {
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.55);
  }
}

/* 等待用户操作(工具授权确认 / ask_user 表单待回答):琥珀色呼吸竖条 + 时间前琥珀圆点。
 * 竖条压在对话项预留的左边缘(与运行中同一位置),只做缓慢呼吸、不做流动 ——
 * 语义上区分:运行中是"自己在动"(光带流动),等待是"卡住等你"(静止呼吸);
 * 琥珀色是全应用统一的"需要你处理"色(执行步骤 dot.denied、工具授权条、表单面板同色),
 * 柔光让它在余光里也能被注意到,但不像原方案那样铺满整条边框(过重)。 */
.conv-waiting {
  position: relative;
}
.conv-wait-bar {
  position: absolute;
  left: 0;
  /* 与运行中光条同一几何:上下各让出 r8 圆角(run-bar 注释) */
  top: 8px;
  bottom: 8px;
  width: 2px;
  border-radius: 999px;
  background: var(--warning);
  box-shadow: 0 0 6px 0 color-mix(in srgb, var(--warning) 55%, transparent);
  animation: wait-breathe 1.6s ease-in-out infinite;
  pointer-events: none;
}
/* 等待态圆点:与运行中圆点同一呼吸动画,只换色;周期与竖条同步(1.6s),读作一个整体 */
.conv-status-dot.wait {
  background: var(--warning);
  animation: conv-breathe 1.6s ease-in-out infinite;
}
@keyframes wait-breathe {
  0%, 100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}

/* 任务已完成(对话正常结束、用户还没点开):绿色静态竖条 + 时间前绿色实心圆点。
 * 与运行中/等待态同一几何位置,但不做任何动画 —— 完成是「已经落定」的状态,
 * 只需要在余光里可辨认,不该和「正在跑」「等你操作」争注意力。 */
.conv-done {
  position: relative;
}
.conv-done-bar {
  position: absolute;
  left: 0;
  /* 与运行中光条同一几何:上下各让出 r8 圆角(run-bar 注释) */
  top: 8px;
  bottom: 8px;
  width: 2px;
  border-radius: 999px;
  background: var(--success);
  pointer-events: none;
}
.conv-status-dot.done {
  background: var(--success);
  opacity: 1;
}

/* 重命名输入框:与标题同字号、同位置,只加一条状态色下划线做「正在编辑」的提示,
 * 背景透明(继承对话项底色),不改变行高以免整列表跳动 */
.conv-rename {
  padding: 0 0 1px;
  border-bottom: 1px solid var(--status);
}

/* 悬停操作区里的图标按钮(置顶 / 删除):20px 见方,hover 反馈用主题浮层色 */
.conv-act {
  width: 20px;
  height: 20px;
  border-radius: var(--xs-radius);
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-secondary);
  background: transparent;
  border: none;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}
.conv-act:hover {
  background: var(--hover-overlay);
  color: var(--text);
}
/* 已置顶的图钉:保持状态色点亮,不因 hover 变回普通色 */
.conv-act.text-status,
.conv-act.text-status:hover {
  color: var(--status);
}
.conv-act-danger:hover {
  background: rgba(255, 0, 0, 0.12);
  color: var(--error);
}

/* 右键菜单:fixed 定位在鼠标处,配色沿用主题变量(深浅主题自动适配) */
.conv-menu {
  position: fixed;
  z-index: 80;
  min-width: 148px;
  padding: 4px;
  border: 1px solid var(--border);
  border-radius: var(--card-radius);
  background: var(--bg);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.28);
}
.conv-menu-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: none;
  border-radius: var(--ctrl-radius);
  background: transparent;
  color: var(--text);
  font-size: 12.5px;
  line-height: 1.2;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.12s ease;
}
.conv-menu-item:hover {
  background: var(--hover-overlay);
}
.conv-menu-danger {
  color: var(--error);
}
.conv-menu-danger:hover {
  background: rgba(255, 0, 0, 0.12);
}
.conv-menu-sep {
  height: 1px;
  margin: 4px 2px;
  background: var(--border);
}

/* 标题溢出横向滚动:外层宽度固定 + overflow hidden,内层整段平移。
 * 关键帧:0~12% 停在开头、12~44% 行进到尾巴、44~56% 停在尾巴、
 * 56~88% 回到开头、88~100% 停在开头(两端各留一点停顿,读起来不晃眼)。 */
.conv-title-inner {
  display: inline-block;
  will-change: transform;
}
.conv-title-inner.scrolling {
  animation: conv-title-marquee var(--marquee-dur, 6s) linear infinite;
}
@keyframes conv-title-marquee {
  0%,
  12% {
    transform: translateX(0);
  }
  44%,
  56% {
    transform: translateX(var(--marquee-shift, 0));
  }
  88%,
  100% {
    transform: translateX(0);
  }
}
/* 用户要求减少动效时,不滚动(仍可用 hover 提示 :title 看全文) */
@media (prefers-reduced-motion: reduce) {
  .conv-title-inner.scrolling {
    animation: none;
  }
}
</style>
