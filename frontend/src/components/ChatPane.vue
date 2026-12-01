<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { AttachMode, ChatMessage, PastedImage, PastedVideo, PickedFile, PickedImage, PickedVideo, QueuedSend, ThinkingCaps, ThinkingLevel } from '../types';
import { segmentsToText } from '../streamModel';
import {
  CheckIcon,
  ChevronDownIcon,
  CodeIcon,
  FolderIcon,
  FolderPlusIcon,
  MemoryIcon,
  PanelLeftCloseIcon,
  PanelLeftOpenIcon,
  RunIcon,
} from './icons';
import type { WailsBgTask, WailsWorkspaceOpener } from '../wails.d';
import MessageList from './MessageList.vue';
import Composer from './Composer.vue';
import BgTasksPanel from './BgTasksPanel.vue';
import MemoryPanel from './MemoryPanel.vue';
import ToolAskBar from './ToolAskBar.vue';
import type { ToolAsk } from './ToolAskBar.vue';
import FormPanel from './FormPanel.vue';
import type { FormAsk } from './FormPanel.vue';
import SendQueue from './SendQueue.vue';

const props = defineProps<{
  convId: string;
  title: string;
  model: string;
  modelOptions: string[];
  messages: ChatMessage[];
  thinking: ThinkingLevel;
  /** 当前模型的思考能力(后端按模型给出;null = 尚未取到,输入区回退通用四档) */
  thinkingCaps: ThinkingCaps | null;
  streaming: boolean;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0 = 不显示) */
  tokRate: number;
  contextTokens: number;
  /** 发送消息快捷键模式(透传给输入区) */
  sendShortcut: 'enter' | 'ctrl' | 'shift';
  /** 左侧历史记录面板是否折叠 */
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  /** 在当前工作区新建对话(复用当前工作区,不复用对话) */
  onNewInWorkspace: () => void;
  /** 「打开工作区」可选方式(null = 尚未检测) */
  workspaceOpeners: WailsWorkspaceOpener[] | null;
  /** 当前选用的打开方式(显示在按钮上,选中后即替换) */
  workspaceOpener: WailsWorkspaceOpener;
  /** 首次展开下拉时懒检测本机环境 */
  onLoadWorkspaceOpeners: () => void;
  /** 用指定方式打开当前对话的工作区 */
  onOpenWorkspaceWith: (openerId: string) => void;
  onModelChange: (name: string) => void;
  onThinkingChange: (level: ThinkingLevel) => void;
  /** 自动批准开关(仅当前对话,透传给输入区) */
  autoApprove: boolean;
  onAutoApproveChange: (on: boolean) => void;
  onSend: (text: string) => void;
  onStop: () => void;
  /** 排队待发送的消息(在输入区上方以列表展示) */
  queued: QueuedSend[];
  /** 把某条排队消息作为「引导」投递给正在进行的回复(不打断本轮) */
  onGuideQueued: (queueId: string) => void;
  /** 改写某条排队消息的正文(返回 false = 未保存) */
  onUpdateQueued: (queueId: string, text: string) => boolean;
  /** 把某条排队消息移出队列 */
  onRemoveQueued: (queueId: string) => void;
  /** 附件按钮菜单(files=任意文件/图片/视频,folder=选文件夹),
   *  父组件把结果放进附件列表,返回值为兜底插入输入框的路径 */
  onAttach: (mode: AttachMode) => Promise<string[]>;
  /** 已附加的图片(透传给输入区) */
  attachments: PickedImage[];
  onRemoveAttachment: (path: string) => void;
  /** 已附加的视频(透传给输入区) */
  videos: PickedVideo[];
  onRemoveVideo: (path: string) => void;
  /** 已附加的文件与文件夹(透传给输入区) */
  files: PickedFile[];
  onRemoveFile: (path: string) => void;
  /** 附件插入顺序(三类共用的 path 序列,输入区按它横排展示) */
  attachOrder: string[];
  /** 宿主读剪贴板里的文件/文件夹(透传给输入区;true = 已作为附件处理) */
  onPasteFiles: () => Promise<boolean>;
  /** 粘贴的大段纯文本(透传给输入区;宿主落盘成工作区文件并作为附件附带路径) */
  onPasteText: (text: string) => void | Promise<void>;
  /** 文件/文件夹拖放到窗口(透传给输入区;返回非空时作为兜底插进输入框) */
  onDropPaths: (paths: string[]) => Promise<string[]>;
  /** 剪贴板图片粘贴(透传给输入区,data URI 交给宿主落盘成附件) */
  onPasteImages: (images: PastedImage[]) => void | Promise<void>;
  /** 剪贴板视频粘贴(透传给输入区,data URI 交给宿主落盘成视频附件) */
  onPasteVideos: (videos: PastedVideo[]) => void | Promise<void>;
  /** 保存展示附件到用户选择位置 */
  onSaveAttachment: (path: string) => void;
  /** 打开文件所在位置(工作区外的交付文件:本来就在用户磁盘上) */
  onRevealAttachment: (path: string) => void;
  /** 读取附件内容(HTML 预览) */
  onReadAttachment: (path: string) => Promise<string | null>;
  /** 获取附件 HTML 本地预览 URL(相对资源可加载) */
  onReadInlineHtml: (path: string) => Promise<string | null>;
  /** 整批附件另存为一个文件夹 */
  onSaveFolder: (group: string, paths: string[]) => void;
  /** 工具授权请求(输入框上方悬浮条) */
  toolAsk: ToolAsk | null;
  onAnswerToolAsk: (callId: string, allow: boolean) => void;
  /** ask_user 表单提问(输入框上方悬浮面板) */
  formAsk: FormAsk | null;
  /** 表单自动跳过剩余秒数(0 = 不显示倒计时,透传给表单面板) */
  formCountdown: number;
  onAnswerForm: (callId: string, answers: string) => void;
  onCancelForm: (callId: string, answers: string) => void;
  /** 用户在表单里开始操作 → 停止该表单的自动跳过计时 */
  onFormInteract: (callId: string) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  /** 回退到此回复(截断其后对话 + 工作区代码回到该版本) */
  onRevertHere: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  /** 打开编辑回复的弹层(App 层单例) */
  onStartEdit: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  /** 继续:中断/异常的回复丢弃半截内容、复用完整上下文重跑本轮 */
  onContinue: (convId: string, msgId: string) => void;
  onOpenPath: (path: string) => void;
  /** 用户发送消息的显式对齐信号(透传给消息列表,用于把 AI 气泡对齐到视口顶部) */
  alignTarget?: { id: string; seq: number } | null;
}>();

/* 记忆面板开关:打开时才向后端取两份记忆,内容由 MemoryPanel 自行读写 */
const memPanelOpen = ref(false);
const toggleMemPanel = () => {
  memPanelOpen.value = !memPanelOpen.value;
};

/* 对话导航浮层开关 */
const navOpen = ref(false);

/* 「打开工作区」下拉开关:首次展开时才请求 Go 端检测本机 IDE(结果缓存) */
const openMenuOpen = ref(false);
const toggleOpenMenu = () => {
  if (!openMenuOpen.value) props.onLoadWorkspaceOpeners();
  openMenuOpen.value = !openMenuOpen.value;
};
const pickOpener = (openerId: string) => {
  openMenuOpen.value = false;
  props.onOpenWorkspaceWith(openerId);
};

/** 左侧主体:直接用当前选用的方式打开工作区(不再只是展开下拉) */
const openWorkspaceNow = () => {
  openMenuOpen.value = false;
  props.onOpenWorkspaceWith(props.workspaceOpener.id);
};

/* ---------- 后台任务(命令工具 background:true 启动的长驻进程) ----------
 * 列表由本组件轮询维护(按钮上的运行中数量、面板内容共用同一份数据),
 * 避免面板开着/关着各有一处轮询。结束任务走宿主 KillBackgroundTask,
 * 与模型调用 background(action=kill) 同一套终止口径。 */
const bgTasks = ref<WailsBgTask[]>([]);
const bgPanelOpen = ref(false);
const bgBusyId = ref('');
const bgError = ref('');

/** 运行中的后台任务数(按钮徽标) */
const runningBgCount = computed(() => bgTasks.value.filter((t) => t.running).length);

/** 拉一次本对话的后台任务快照(浏览器预览模式无 window.go,静默跳过) */
const refreshBgTasks = async () => {
  const api = window.go?.main?.App;
  if (!api?.ListBackgroundTasks || !props.convId) {
    bgTasks.value = [];
    return;
  }
  try {
    bgTasks.value = await api.ListBackgroundTasks(props.convId);
  } catch {
    /* 轮询失败不打扰用户:下一轮自愈 */
    return;
  }
  // 任务清空(全部退出/被结束)后收起面板,避免下次出现任务时残留展开态
  if (bgTasks.value.length === 0) bgPanelOpen.value = false;
};

/** 结束一个后台任务,随后刷新列表 */
const killBgTask = async (taskId: string) => {
  const api = window.go?.main?.App;
  if (!api?.KillBackgroundTask || bgBusyId.value) return;
  bgBusyId.value = taskId;
  bgError.value = '';
  try {
    await api.KillBackgroundTask(props.convId, taskId);
  } catch (e) {
    bgError.value = String((e as Error)?.message || e);
  } finally {
    bgBusyId.value = '';
    await refreshBgTasks();
  }
};

const toggleBgPanel = () => {
  bgPanelOpen.value = !bgPanelOpen.value;
  if (bgPanelOpen.value) {
    bgError.value = '';
    void refreshBgTasks();
  }
};

/* 常驻轮询:3 秒一次(数据量极小),切对话时立刻刷新一次 */
let bgTimer: number | undefined;
onMounted(() => {
  void refreshBgTasks();
  bgTimer = window.setInterval(() => void refreshBgTasks(), 3000);
});
onBeforeUnmount(() => {
  if (bgTimer !== undefined) window.clearInterval(bgTimer);
});
watch(
  () => props.convId,
  () => {
    bgPanelOpen.value = false;
    bgTasks.value = [];
    void refreshBgTasks();
    memPanelOpen.value = false; // 记忆跟着工作区走,换对话必须重开面板
  }
);

/* 消息列表实例:跳转到指定消息(长列表虚拟滚动下需由列表自行扩窗再定位) */
const listRef = ref<{ scrollToMessage?: (id: string) => void } | null>(null);

/** 跳转到指定消息并关闭导航 */
const jumpToMsg = (id: string) => {
  navOpen.value = false;
  listRef.value?.scrollToMessage?.(id);
};

/* 输入区实例:新建对话后把焦点交还输入框,方便直接输入 */
const composerRef = ref<{ focusInput?: () => void } | null>(null);

/** 聚焦输入框(新建对话后由 App 调用) */
const focusComposer = () => composerRef.value?.focusInput?.();

defineExpose({ jumpToMsg, focusComposer });
</script>

<template>
  <main class="flex-1 min-w-0 flex flex-col min-h-0 relative">
    <div class="flex-none relative z-20 flex items-center gap-2.5 px-3.5 h-12 border-b border-border">
      <button
        class="icon-btn pane-btn-icon"
        :title="sidebarCollapsed ? '展开历史记录 (Ctrl+B)' : '折叠历史记录 (Ctrl+B)'"
        :aria-label="sidebarCollapsed ? '展开历史记录' : '折叠历史记录'"
        @click="onToggleSidebar"
      >
        <PanelLeftOpenIcon v-if="sidebarCollapsed" />
        <PanelLeftCloseIcon v-else />
      </button>
      <span class="text-sm font-semibold tracking-[0.01em] whitespace-nowrap overflow-hidden text-ellipsis min-w-0">{{ title }}</span>
      <div class="flex-1 min-w-2"></div>
      <div class="flex-none flex items-center gap-2">
        <!-- 后台任务:仅当本对话有后台任务时才出现,点开看长驻进程并可手动结束 -->
        <div v-if="bgTasks.length > 0" class="relative flex items-center">
          <button
            class="pane-btn"
            :class="bgPanelOpen ? 'is-open' : ''"
            :title="runningBgCount > 0 ? `后台任务(${runningBgCount} 个运行中)` : '后台任务'"
            aria-label="后台任务"
            aria-haspopup="dialog"
            :aria-expanded="bgPanelOpen"
            @click="toggleBgPanel"
          >
            <RunIcon />
            <span class="pane-btn-label">后台任务</span>
            <span v-if="runningBgCount > 0" class="bg-task-badge">{{ runningBgCount }}</span>
          </button>
          <BgTasksPanel
            v-if="bgPanelOpen"
            :tasks="bgTasks"
            :busy-id="bgBusyId"
            :error="bgError"
            :on-kill="killBgTask"
            :on-close="() => (bgPanelOpen = false)"
          />
        </div>
        <!-- 记忆:查看与编辑工作区记忆(MEMORY.md)与全局记忆,保存后下一轮即生效 -->
        <div class="relative flex items-center">
          <button
            class="pane-btn"
            :class="memPanelOpen ? 'is-open' : ''"
            title="记忆(工作区与全局)"
            aria-label="记忆"
            aria-haspopup="dialog"
            :aria-expanded="memPanelOpen"
            @click="toggleMemPanel"
          >
            <MemoryIcon />
            <span class="pane-btn-label">记忆</span>
          </button>
          <MemoryPanel v-if="memPanelOpen" :conv-id="convId" :on-close="() => (memPanelOpen = false)" />
        </div>
        <!-- 打开工作区:拆分按钮——左侧主体直接打开,右侧箭头展开下拉换打开方式 -->
        <div class="relative flex items-center">
          <div class="ws-split" :class="openMenuOpen ? 'is-open' : ''">
            <button
              class="ws-split-main"
              :title="`用${workspaceOpener.name}打开工作区`"
              :aria-label="`用${workspaceOpener.name}打开工作区`"
              @click="openWorkspaceNow"
            >
              <FolderIcon v-if="workspaceOpener.kind === 'explorer'" />
              <CodeIcon v-else />
              <span class="pane-btn-label">{{ workspaceOpener.name }}</span>
            </button>
            <button
              class="ws-split-arrow"
              title="选择打开方式"
              aria-label="选择打开方式"
              aria-haspopup="menu"
              :aria-expanded="openMenuOpen"
              @click="toggleOpenMenu"
            >
              <ChevronDownIcon class="pane-btn-chevron" :class="openMenuOpen ? 'is-open' : ''" />
            </button>
          </div>
          <template v-if="openMenuOpen">
            <div class="fixed inset-0 z-30" @click="openMenuOpen = false" />
            <div
              class="absolute right-0 top-full mt-1 z-40 w-[200px] py-1 bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.35)]"
              role="menu"
            >
              <div v-if="!workspaceOpeners" class="px-3 py-2 text-[11px] text-text-secondary">正在检测本机环境…</div>
              <template v-else>
                <button
                  v-for="o in workspaceOpeners"
                  :key="o.id"
                  class="ws-opener-item"
                  :class="o.id === workspaceOpener.id ? 'is-active' : ''"
                  role="menuitemradio"
                  :aria-checked="o.id === workspaceOpener.id"
                  :title="o.kind === 'explorer' ? '在资源管理器中打开工作区' : `用 ${o.name} 打开工作区`"
                  @click="pickOpener(o.id)"
                >
                  <FolderIcon v-if="o.kind === 'explorer'" />
                  <CodeIcon v-else />
                  <span class="flex-1 text-left overflow-hidden text-ellipsis whitespace-nowrap">{{ o.name }}</span>
                  <CheckIcon v-if="o.id === workspaceOpener.id" class="ws-opener-check" />
                </button>
              </template>
            </div>
          </template>
        </div>
        <button class="pane-btn" title="在当前工作区新建对话" aria-label="在当前工作区新建对话" @click="onNewInWorkspace()">
          <FolderPlusIcon />
          <span class="pane-btn-label">新对话</span>
        </button>
      </div>
    </div>
    <MessageList
      ref="listRef"
      :conv-id="convId"
      :messages="messages"
      :streaming="streaming"
      :stream-rate="streamRate"
      :tok-rate="tokRate"
      :align-target="alignTarget"
      :on-save-attachment="onSaveAttachment"
      :on-reveal-attachment="onRevealAttachment"
      :on-read-attachment="onReadAttachment"
      :on-read-inline-html="onReadInlineHtml"
      :on-save-folder="onSaveFolder"
      :on-regenerate="onRegenerate"
      :on-revert-here="onRevertHere"
      :on-fork="onFork"
      :on-start-edit="onStartEdit"
      :on-delete-msg="onDeleteMsg"
      :on-reanswer="onReanswer"
      :on-continue="onContinue"
      :on-open-path="onOpenPath"
    />
    <template v-if="navOpen">
      <div class="fixed left-0 right-0 bottom-0 z-25" style="top: var(--titlebar-h, 44px)" @click="navOpen = false" />
      <div class="absolute right-3 bottom-[132px] w-[340px] max-h-[320px] flex flex-col bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] z-30 overflow-hidden">
        <div class="flex-none px-3 py-2 text-xs font-semibold text-text-secondary border-b border-border">对话记录({{ messages.length }})</div>
        <div class="flex-1 min-h-0 overflow-y-auto p-1 scroll">
          <div v-if="messages.length === 0" class="px-3 py-[18px] text-center text-[13px] text-text-secondary">暂无消息</div>
          <button
            v-for="m in messages"
            :key="m.id"
            class="flex items-start gap-2 w-full text-left px-2 py-1.5 rounded hover:bg-hover-overlay"
            @click="jumpToMsg(m.id)"
          >
            <span
              class="flex-none mt-px text-[10px] leading-4 rounded px-1.5"
              :class="m.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"
            >{{ m.role === 'user' ? '我' : 'AI' }}</span>
            <span class="text-xs leading-normal text-text line-clamp-2 break-words">
              {{ m.role === 'user' ? m.text || '(空)' : segmentsToText(m.segments) || m.text || '(空回复)' }}
            </span>
          </button>
        </div>
      </div>
    </template>
    <ToolAskBar :ask="toolAsk" :on-answer="onAnswerToolAsk" />
    <FormPanel
      :form="formAsk"
      :countdown="formCountdown"
      :on-answer="onAnswerForm"
      :on-cancel="onCancelForm"
      :on-interact="onFormInteract"
    />
    <SendQueue
      :queued="queued"
      :busy="streaming"
      :on-guide="onGuideQueued"
      :on-update="onUpdateQueued"
      :on-remove="onRemoveQueued"
    />
    <Composer
      ref="composerRef"
      :model="model"
      :model-options="modelOptions"
      :thinking="thinking"
      :thinking-caps="thinkingCaps"
      :streaming="streaming"
      :context-tokens="contextTokens"
      :send-shortcut="sendShortcut"
      :draft-key="convId"
      :on-model-change="onModelChange"
      :on-thinking-change="onThinkingChange"
      :auto-approve="autoApprove"
      :on-auto-approve-change="onAutoApproveChange"
      :on-toggle-nav="() => (navOpen = !navOpen)"
      :on-send="onSend"
      :on-stop="onStop"
      :on-attach="onAttach"
      :attachments="attachments"
      :on-remove-attachment="onRemoveAttachment"
      :videos="videos"
      :on-remove-video="onRemoveVideo"
      :files="files"
      :attach-order="attachOrder"
      :on-remove-file="onRemoveFile"
      :on-paste-files="onPasteFiles"
      :on-paste-text="onPasteText"
      :on-drop-paths="onDropPaths"
      :on-paste-images="onPasteImages"
      :on-paste-videos="onPasteVideos"
    />
  </main>
</template>
