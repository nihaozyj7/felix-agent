<script setup lang="ts">
import { type PermissionMode } from '../utils/permission';
import { computed, provide, ref, watch } from 'vue';
import { mascotWaitingKey } from '../composables/useMascot';
import type { AttachMode, ChatMessage, CompactRunState, PastedImage, PickedFile, PickedImage, QueuedSend, ThinkingCaps, ThinkingLevel } from '../types';
import {
  CheckIcon,
  ChevronDownIcon,
  CodeIcon,
  FolderIcon,
  FolderPlusIcon,
  LayersIcon,
  PanelLeftCloseIcon,
  PanelLeftOpenIcon,
} from './icons';
import type { WailsWorkspaceOpener, WailsCompactRecord, WailsContextInspect, WailsContextInspectDetail } from '../wails.d';
import MessageList from './MessageList.vue';
import Composer from './Composer.vue';
import ChatWelcome from './ChatWelcome.vue';
import ChatNavRail from './ChatNavRail.vue';
import ChatNavDrawer from './ChatNavDrawer.vue';
import ContextPanel from './ContextPanel.vue';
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
  /** 当前模型的思考能力(后端按模型给出;null = 尚未取到,输入区回退通用档位) */
  thinkingCaps: ThinkingCaps | null;
  streaming: boolean;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0 = 不显示) */
  tokRate: number;
  /** 当前流式回复的「当前速度」(token/秒,本次请求最近几秒的实时速率;0 = 此刻没在输出) */
  liveTokRate: number;
  /** 发送消息快捷键模式(透传给输入区) */
  sendShortcut: 'enter' | 'ctrl' | 'shift';
  /** 承接「待建新会话」槽('')草稿的对话 id:输入区据此把半句话搬到新对话的草稿槽
   *  (见 App.vue 的 pendingDraftTakeover;透传给输入区) */
  draftTakeover: string;
  /** 左侧历史记录面板是否折叠 */
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  /** 在当前工作区新建对话(复用当前工作区,不复用对话) */
  onNewInWorkspace: () => void;
  /** 当前对话的工作区路径(空 = 尚未创建工作区,此时不显示「打开工作区」按钮) */
  workspace: string;
  recentProjects: string[];
  onChooseWorkspace: (path?: string) => void;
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
  /** 取任意模型的思考能力(输入区级联下拉预览各模型档位用) */
  onLoadCaps?: (name: string) => Promise<ThinkingCaps | null>;
  /** Loop 验收开关(仅当前对话,透传给输入区) */
  loopMode: boolean;
  permissionMode: PermissionMode;
  onPermissionChange: (mode: PermissionMode) => void;
  onLoopChange: (on: boolean) => void;
  onSend: (text: string) => void;
  onStop: () => void;
  /** 排队待发送的消息(在输入区上方以列表展示) */
  queued: QueuedSend[];
  /** 把某条排队消息作为「引导」投递给正在进行的回复(不打断本轮) */
  onGuideQueued: (queueId: string, asGuide: boolean) => void;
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
  onAnswerForm: (callId: string, answers: string) => void;
  onCancelForm: (callId: string, answers: string) => void;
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
  onOpenPath: (path: string, external?: boolean) => void;
  /** 用户发送消息的显式对齐信号(透传给消息列表,用于把 AI 气泡对齐到视口顶部) */
  alignTarget?: { id: string; seq: number } | null;
  /** 手动压缩当前对话上下文(上下文面板的「上下文」tab):返回摘要与覆盖条数 */
  onCompressContext: (quality: 'quality' | 'max') => Promise<{ summary: string; coveredCount: number }>;
  /** 当前对话的压缩运行态(App 层维护):压缩中上下文面板换成过程视图,关面板要确认 */
  compactRun?: CompactRunState | null;
  /** 停止当前对话的手动压缩 */
  onCancelCompact?: () => void;
  /** 查看当前上下文构成(只读):固定开销 + 逐条消息的估算占用 */
  onInspectContext: () => Promise<WailsContextInspect>;
  /** 取上下文清单某一项的全文(点开详情) */
  onInspectContextDetail: (index: number) => Promise<WailsContextInspectDetail>;
  /** 最近的压缩记录(新的在前) */
  onCompactHistory: () => Promise<WailsCompactRecord[]>;
}>();
provide(mascotWaitingKey, computed(() => props.toolAsk ? 'approval' : props.formAsk ? 'form' : null));
provide('referenceDelivery', (path: string) => props.onDropPaths([path]));

/* 上下文弹层:打开时才向后端取三份常驻文件,内容由 ContextPanel 自行读写;
 * 关闭由弹层自己处理(遮罩/✕/Esc),按钮只负责打开——弹层的遮罩会盖住本按钮 */
const ctxPanelOpen = ref(false);

/* 对话记录抽屉开关(由右侧位置指示器顶部的导航按钮打开,见 ChatNavRail) */
const navOpen = ref(false);
/** 当前阅读位置的消息下标(消息列表按视口位置实时上报,用于刻度高亮与抽屉内高亮) */
const navActiveIndex = ref(0);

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

/* 切对话:上下文面板里的项目规范/记忆跟着工作区走,换对话必须重开 */
watch(
  () => props.convId,
  () => {
    ctxPanelOpen.value = false;
    navOpen.value = false;
    navActiveIndex.value = 0;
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
  <main class="pane-card flex-1 min-w-0 flex flex-col min-h-0 relative">
    <!-- 面板顶栏:不画下分割线(与消息区连成一片),左右内边距与行内按钮的上下留白同为 10px -->
    <div class="flex-none relative z-20 flex items-center gap-2.5 px-2.5 h-12">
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
        <!-- 上下文:项目规范(AGENTS.md)、工作区记忆与全局记忆,保存后下一轮即生效 -->
        <div class="relative flex items-center">
          <button
            class="pane-btn"
            :class="ctxPanelOpen ? 'is-open' : ''"
            title="上下文(项目规范与记忆)"
            aria-label="上下文"
            aria-haspopup="dialog"
            :aria-expanded="ctxPanelOpen"
            @click="ctxPanelOpen = true"
          >
            <LayersIcon />
            <span class="pane-btn-label">上下文</span>
          </button>
          <ContextPanel
            v-if="ctxPanelOpen"
            :conv-id="convId"
            :has-workspace="!!workspace"
            :on-close="() => (ctxPanelOpen = false)"
            :on-compress="onCompressContext"
            :compact-run="compactRun"
            :on-cancel-compact="onCancelCompact"
            :on-inspect="onInspectContext"
            :on-inspect-detail="onInspectContextDetail"
            :on-history="onCompactHistory"
          />
        </div>
        <!-- 打开工作区:拆分按钮——左侧主体直接打开,右侧箭头展开下拉换打开方式。
             还没有工作区(临时对话刚建、默认工作区尚未创建)时不显示:此时点了也只会去开一个空目录 -->
        <div v-if="workspace" class="relative flex items-center">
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
            <div class="fixed inset-0 z-30" v-dismiss="() => (openMenuOpen = false)" />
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
    <!-- 消息区 + 右侧对话位置指示器:刻度条是消息区的一部分(见 ChatNavRail.vue),
         抽屉盖住的也只是消息区,不压输入区 -->
    <div v-show="messages.length" class="relative flex-1 min-h-0 flex">
      <MessageList
        ref="listRef"
        :conv-id="convId"
        :messages="messages"
        :streaming="streaming"
        :stream-rate="streamRate"
        :tok-rate="tokRate"
        :live-tok-rate="liveTokRate"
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
        @progress="(i: number) => (navActiveIndex = i)"
      />
      <!-- 位置指示器只在有消息时出现:空对话没有「位置」可言,留一条空刻度反而抢注意力 -->
      <ChatNavRail
        v-if="messages.length > 0"
        :messages="messages"
        :active-index="navActiveIndex"
        :on-jump="jumpToMsg"
        :on-open-drawer="() => (navOpen = true)"
      />
      <ChatNavDrawer
        v-if="navOpen"
        :messages="messages"
        :active-index="navActiveIndex"
        :on-jump="jumpToMsg"
        :on-close="() => (navOpen = false)"
      />
    </div>
    <ToolAskBar :ask="toolAsk" :on-answer="onAnswerToolAsk" />
    <FormPanel
      :form="formAsk"
      :on-answer="onAnswerForm"
      :on-cancel="onCancelForm"
    />
    <SendQueue
      :queued="queued"
      :busy="streaming"
      :on-guide="onGuideQueued"
      :on-update="onUpdateQueued"
      :on-remove="onRemoveQueued"
    />
    <ChatWelcome :visible="!messages.length" :conv-id="convId" :workspace="workspace"
      :images="attachments.length" :files="files.length" :recent="recentProjects" @choose="onChooseWorkspace">
      <Composer
        ref="composerRef"
        :welcome="!messages.length"
        :model="model"
        :model-options="modelOptions"
        :thinking="thinking"
        :thinking-caps="thinkingCaps"
        :streaming="streaming"
        :send-shortcut="sendShortcut"
        :draft-key="convId"
        :draft-takeover="draftTakeover"
        :on-model-change="onModelChange"
        :on-thinking-change="onThinkingChange"
        :on-load-caps="onLoadCaps"
        :permission-mode="permissionMode" :on-permission-change="onPermissionChange"
        :loop-mode="loopMode" :on-loop-change="onLoopChange"
        :on-send="onSend"
        :on-stop="onStop"
        :on-attach="onAttach"
        :attachments="attachments"
        :on-remove-attachment="onRemoveAttachment"
        :files="files"
        :attach-order="attachOrder"
        :on-remove-file="onRemoveFile"
        :on-paste-files="onPasteFiles"
        :on-paste-text="onPasteText"
        :on-drop-paths="onDropPaths"
        :on-paste-images="onPasteImages"
      />
    </ChatWelcome>
  </main>
</template>