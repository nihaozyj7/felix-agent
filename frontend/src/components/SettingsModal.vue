<script setup lang="ts">
/**
 * 设置弹层外壳:标题栏与分区标签页、草稿与串行保存队列(去抖/立即落盘)、
 * 打开时的自动扫描(useSettingsScan)、轻量浮层提示与 Esc 分派。
 *
 * 各标签页正文拆在 `Settings*Page.vue` 子组件里:子页拿到草稿 `draft` 与提交函数
 * `onChange`(见 composables/useSettingsChange),修改一律交回本组件落盘。
 */
import { ref, watch, nextTick, onBeforeUnmount } from 'vue';
import type { MobileWebStatus, MCPStatus, PromptInfo, Settings, Skill } from '../types';
import {
  BotIcon, ChatBubbleIcon, CloseIcon, FileIcon, LayersIcon, SettingsIcon, SparkIcon, ToolIcon,
} from './icons';
import { useSettingsScan } from '../composables/useSettingsScan';
import type { SettingsChangeMode } from '../composables/useSettingsChange';
import SettingsGeneralPage from './SettingsGeneralPage.vue';
import SettingsChatPage from './SettingsChatPage.vue';
import SettingsModelsPage from './SettingsModelsPage.vue';
import SettingsToolsPage from './SettingsToolsPage.vue';
import SettingsMcpSkillsPage from './SettingsMcpSkillsPage.vue';
import SettingsPromptsPage from './SettingsPromptsPage.vue';
import SettingsSystemPage from './SettingsSystemPage.vue';

const props = defineProps<{
  open: boolean;
  initial: Settings;
  onClose: () => void;
  onSave: (data: Settings) => void | Promise<void>;
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>;
  /** MCP:刷新连接并返回状态 */
  onRefreshMCP: () => Promise<MCPStatus[]>;
  /** 技能:扫描列表 */
  onListSkills: () => Promise<Skill[]>;
  /** 技能:默认目录(始终扫描) */
  onDefaultSkillDir: () => Promise<string>;
  /** 选择文件夹(浏览器模式返回 null) */
  onBrowseFolder: () => Promise<string | null>;
  /** 技能:在系统资源管理器中打开目录 */
  onOpenDir: (path: string) => void;
  /** 提示词:列出全部可编辑片段 */
  onListPrompts: () => Promise<PromptInfo[]>;
  /** 提示词:保存覆盖 */
  onSavePrompt: (key: string, text: string) => Promise<void>;
  /** 提示词:重置为出厂默认 */
  onResetPrompt: (key: string) => Promise<void>;
  /** 提示词:样例变量渲染预览 */
  onPreviewPrompt: (key: string, text: string) => Promise<string>;
  /** 提示词:导出整份文件(返回路径) */
  onExportPrompts: () => Promise<string>;
  /** 提示词:文件所在目录(展示 + 打开) */
  promptDir: string;
  onToggleMobileWeb: (enabled: boolean) => Promise<MobileWebStatus>;
  /** 手机局域网访问:当前状态(候选链接 + 防火墙提示);服务未开启时 urls 为空 */
  onMobileWebStatus: () => Promise<MobileWebStatus>;
  /** 再次尝试放行防火墙(不换口令) */
  onRetryMobileWebFirewall: () => Promise<MobileWebStatus>;
}>();

/** 设置分区(顶部标签页:每个标签页独立内容,互斥显示) */
const SET_TABS = [
  { key: 'basic', label: '通用', icon: SettingsIcon },
  { key: 'chat', label: '对话', icon: ChatBubbleIcon },
  { key: 'models', label: '模型', icon: BotIcon },
  { key: 'tools', label: '工具', icon: ToolIcon },
  { key: 'mcpskills', label: 'MCP 与技能', icon: SparkIcon },
  { key: 'prompts', label: '提示词', icon: FileIcon },
  { key: 'system', label: '系统', icon: LayersIcon },
] as const;
type SetTabKey = (typeof SET_TABS)[number]['key'];

/* ---------- 状态 ---------- */
const draft = ref<Settings>(props.initial);

/* ---------- 落盘:输入类字段去抖,离散控件立即(共用一条串行通道) ----------
 * 每次 props.onSave 都要让 Go 走一遍完整 SaveConfig:2 次 DPAPI(设置里含密钥)+
 * MarshalIndent + 2 次 fsync 的原子写 + `.bak` 轮转。文本输入与滑块是**逐字符/逐像素**
 * 事件 —— 粘贴一段 30 字符的密钥就是 30 次落盘、60 次 fsync,`.bak` 也退化成
 * 「上一个字符的版本」。所以输入类字段(子页的 setInput)改成去抖,并在
 * **切页 / 关弹窗 / 卸载**时立刻 flush,保证最后一次编辑一定落盘(不会「停手后没保存」)。
 *
 * 所有写点共用一条通道:props.onSave 会 await 后端,两次并发调用可能乱序覆盖
 * (先发起的后返回 → 旧设置盖掉新设置)。所以同一时刻只跑一次写,期间来的新值只留
 * 最新一份,等当前这次写完后接着写它。 */
const SAVE_DEBOUNCE_MS = 350;
/** 待落盘的最新设置(去抖窗口内只保留最后一次编辑) */
let pendingSave: Settings | null = null;
let saveTimer: number | null = null;
/** 正在进行中的写盘任务(串行:同一时刻只有一条) */
let saveTask: Promise<void> | null = null;

/** 把待落盘的设置写完(返回的 Promise 在「队列写空」时才 resolve,
 *  所以 await 它之后紧接着让后端按新设置动作(如 MCP 重连)是安全的) */
const drainSave = (): Promise<void> => {
  if (saveTask) return saveTask;
  if (!pendingSave) return Promise.resolve();
  saveTask = (async () => {
    try {
      while (pendingSave) {
        const data = pendingSave;
        pendingSave = null;
        await props.onSave(data);
      }
    } finally {
      saveTask = null;
    }
  })();
  return saveTask;
};

/** 立刻 flush 掉去抖窗口里还没落盘的修改(切页 / 关弹窗 / 卸载) */
const flushSave = async (): Promise<void> => {
  if (saveTimer !== null) {
    window.clearTimeout(saveTimer);
    saveTimer = null;
  }
  await drainSave();
};

/** 去抖落盘:输入类字段(文本逐键输入、滑块拖动)走这里 */
const queueSave = (data: Settings): void => {
  pendingSave = data;
  if (saveTimer !== null) window.clearTimeout(saveTimer);
  saveTimer = window.setTimeout(() => {
    saveTimer = null;
    void drainSave();
  }, SAVE_DEBOUNCE_MS);
};

/** 立即落盘:下拉/开关/按钮这类「一次交互」的修改。仍走同一条串行通道,
 *  不会与去抖窗口里的那一笔互相覆盖 */
const saveNow = (data: Settings): Promise<void> => {
  pendingSave = data;
  return flushSave();
};

/** 子页交回的新草稿:更新草稿 + 按落盘方式写(now 返回写盘 Promise,便于子页等写完再动作) */
const applySettingsChange = (next: Settings, mode: SettingsChangeMode = 'now'): void | Promise<void> => {
  draft.value = next;
  if (mode === 'debounce') {
    queueSave(next);
    return;
  }
  return saveNow(next);
};

/** 当前标签页:标签页之间互斥显示(不再是一页内锚点滚动) */
const activeTab = ref<SetTabKey>('basic');
/** 已挂载的标签页:首次激活才渲染正文,之后保留 DOM —— 打开设置时不必一次性渲染
 * 全部表单,同时保住各页的局部状态(模型添加行、技能目录输入、提示词编辑中的草稿) */
const loadedTabs = ref<Record<string, boolean>>({ basic: true });
/** 内容区滚动容器(各页共用,切页时归零) */
const contentEl = ref<HTMLElement | null>(null);
/** MCP 与技能页(MCP 编辑子弹窗在它里面, Esc 要先问它) */
const mcpPageRef = ref<InstanceType<typeof SettingsMcpSkillsPage> | null>(null);

/** 切换标签页:首次进入才挂载该页,并把共用的滚动容器回到顶部 */
const selectTab = (key: SetTabKey) => {
  if (activeTab.value === key) return;
  /* 切页即 flush:去抖窗口里没落盘的输入不留到切页之后再写(它在原页已经改完了) */
  void flushSave();
  activeTab.value = key;
  loadedTabs.value[key] = true;
  /* 切到 MCP/SKILLS 页时补一次技能扫描:定时比对已不再无条件扫盘(见 useSettingsScan
   * 的 skillsActive),不留「技能页打开着却看到旧列表」 */
  if (key === 'mcpskills') void scan.scanSkillsQuiet();
  void nextTick(() => {
    if (contentEl.value) contentEl.value.scrollTop = 0;
  });
};

/* 轻量浮层提示(测试连接、复制链接等一次性反馈,自动消失;不使用全局 Toast 以免被设置弹窗遮挡) */
const setToast = ref<{ text: string; ok: boolean | null } | null>(null);
let setToastTimer: number | null = null;

const showToast = (text: string, ok: boolean | null = null) => {
  setToast.value = { text, ok };
  if (setToastTimer !== null) window.clearTimeout(setToastTimer);
  setToastTimer = window.setTimeout(() => {
    setToast.value = null;
    setToastTimer = null;
  }, 3200);
};

/* MCP 状态与技能列表由 composables/useSettingsScan 持有(getter 注入避免 props 循环依赖);
 * 数据主要给「MCP 与技能」子页展示,弹层自己负责开/停扫描与打开时的状态清空 */
const scan = useSettingsScan({
  onRefreshMCP: () => props.onRefreshMCP(),
  onListSkills: () => props.onListSkills(),
  onDefaultSkillDir: () => props.onDefaultSkillDir(),
  skillsActive: () => activeTab.value === 'mcpskills',
});
const { mcpStatus, mcpError, skills, defaultSkillDir, skillError, startAutoScan, stopAutoScan } = scan;

/** 子页写回 MCP 错误提示(扫描状态与编辑弹层的表单校验提示共用同一个位置) */
const setMcpError = (msg: string | null): void => {
  mcpError.value = msg;
};

/* 打开时同步草稿(仅打开瞬间,不跟随外部 initial 变化,避免保存循环重置输入)。
 * immediate:组件由外层 v-if 控制、仅在打开时创建,创建瞬间即执行重置。 */
watch(
  () => props.open,
  (open) => {
    if (!open) {
      /* 关弹窗:先把手头还没落盘的修改(去抖窗口里的输入)立刻写掉,再停掉后台扫描 */
      void flushSave();
      stopAutoScan();
      return;
    }
    /* 浅拷贝 initial:后续所有修改均走不可变更新(见各子页的 onChange),不可原地改嵌套数组 */
    draft.value = { ...props.initial };
    /* 打开时回到第一页(上次停留的标签页与滚动位置不保留):只挂载「基本」,其余首次点开才渲染 */
    activeTab.value = 'basic';
    loadedTabs.value = { basic: true };
    mcpStatus.value = null;
    mcpError.value = null;
    skills.value = [];
    skillError.value = null;
    setToast.value = null;
    /* 打开即自动扫描(重连/校验 MCP + 重扫技能),之后定时静默比对,有变化才刷新界面 */
    startAutoScan();
  },
  { immediate: true }
);

/* Esc 关闭:优先让「MCP 与技能」页关掉它自己的 MCP 编辑子弹窗(若打开),否则关闭整个设置面板 */
watch(
  () => props.open,
  (open, _previous, onCleanup) => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (mcpPageRef.value?.handleEsc?.()) return;
      props.onClose();
    };
    window.addEventListener('keydown', onKey);
    onCleanup(() => window.removeEventListener('keydown', onKey));
  },
  { immediate: true }
);

/* 卸载时清理浮层定时器与自动扫描;顺手把去抖窗口里还没落盘的修改立刻写掉
 * (设置弹窗由外层 v-if 控制,关闭即卸载 —— 这是「最后一次编辑一定保存」的兜底) */
onBeforeUnmount(() => {
  if (setToastTimer !== null) window.clearTimeout(setToastTimer);
  stopAutoScan();
  void flushSave();
});
</script>

<template>
  <div v-if="open" id="settings-overlay" class="overlay" v-dismiss="onClose">
    <div class="dialog settings-dialog" @click.stop>
      <div class="settings-head">
        <span class="settings-title">
          <span class="mono">SETTINGS</span>设置
        </span>

        <!-- 分区导航:标签页(在标题栏内左对齐),点击切换正文,不再做锚点滚动 -->
        <div class="settings-tabs" role="tablist" aria-label="设置分区">
          <button
            v-for="t in SET_TABS"
            :key="t.key"
            role="tab"
            :aria-selected="activeTab === t.key"
            class="set-tab"
            :class="{ active: activeTab === t.key }"
            @click="selectTab(t.key)"
          >
            <component :is="t.icon" aria-hidden="true" />
            <span class="set-tab-label" :data-label="t.label">{{ t.label }}</span>
          </button>
        </div>

        <button class="icon-btn" aria-label="关闭设置" @click="onClose">
          <CloseIcon />
        </button>
      </div>

      <div class="settings-body">
        <!-- 一次性反馈浮层(测试连接结果等):浮在内容之上,数秒后自动消失 -->
        <div v-if="setToast" class="set-toast" :class="{ err: setToast.ok === false }" role="status">
          {{ setToast.text }}
        </div>

        <div ref="contentEl" class="settings-content">
          <SettingsGeneralPage
            v-if="loadedTabs.basic"
            v-show="activeTab === 'basic'"
            :draft="draft"
            :on-change="applySettingsChange"
          />

          <SettingsChatPage
            v-if="loadedTabs.chat"
            v-show="activeTab === 'chat'"
            :draft="draft"
            :on-change="applySettingsChange"
          />

          <SettingsModelsPage
            v-if="loadedTabs.models"
            v-show="activeTab === 'models'"
            :draft="draft"
            :on-fetch-models="onFetchModels"
            :on-change="applySettingsChange"
            :show-toast="showToast"
          />

          <SettingsToolsPage
            v-if="loadedTabs.tools"
            v-show="activeTab === 'tools'"
            :draft="draft"
            :on-change="applySettingsChange"
          />

          <SettingsMcpSkillsPage
            v-if="loadedTabs.mcpskills"
            v-show="activeTab === 'mcpskills'"
            ref="mcpPageRef"
            :draft="draft"
            :on-change="applySettingsChange"
            :show-toast="showToast"
            :mcp-status="mcpStatus"
            :mcp-error="mcpError"
            :set-mcp-error="setMcpError"
            :skills="skills"
            :default-skill-dir="defaultSkillDir"
            :skill-error="skillError"
            :on-auto-scan="scan.autoScan"
            :on-scan-skills="scan.scanSkillsQuiet"
            :on-browse-folder="onBrowseFolder"
            :on-open-dir="onOpenDir"
          />

          <SettingsPromptsPage
            v-if="loadedTabs.prompts"
            v-show="activeTab === 'prompts'"
            :on-list="onListPrompts"
            :on-save="onSavePrompt"
            :on-reset="onResetPrompt"
            :on-preview="onPreviewPrompt"
            :on-export="onExportPrompts"
            :on-open-dir="onOpenDir"
            :prompt-dir="promptDir"
          />

          <SettingsSystemPage
            v-if="loadedTabs.system"
            v-show="activeTab === 'system'"
            :draft="draft"
            :on-change="applySettingsChange"
            :show-toast="showToast"
            :on-toggle-mobile-web="onToggleMobileWeb"
            :on-mobile-web-status="onMobileWebStatus"
            :on-retry-mobile-web-firewall="onRetryMobileWebFirewall"
          />
        </div>
      </div>
    </div>
  </div>
</template>
