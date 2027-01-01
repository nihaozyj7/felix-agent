<script setup lang="ts">
/**
 * 设置 →「MCP 与技能」子页:内置网页搜索、第三方绘图、MCP 服务器(增删改 + 编辑弹层)、
 * 技能目录与已扫描技能。
 *
 * 草稿由设置弹层持有:所有修改经 onChange 交回(now 立即落盘 / debounce 去抖);
 * MCP 连接状态与技能列表来自设置弹层的 `useSettingsScan`(props 传入、只读展示)。
 * MCP 编辑弹层由本页自己持有,通过 defineExpose 的 handleEsc 让设置弹层优先关它。
 */
import { computed, ref } from 'vue';
import type { MCPServer, MCPStatus, Settings, Skill } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import FelixHint from './FelixHint.vue';
import FelixScene from './FelixScene.vue';
import {
  EyeIcon, EyeOffIcon, FolderIcon, LayersIcon, SearchIcon, SparkIcon, XSmallIcon,
} from './icons';
import type { SettingsCommit } from '../composables/useSettingsChange';

const props = defineProps<{
  showSkills: boolean;
  draft: Settings;
  onChange: SettingsCommit;
  /** 轻量浮层提示(复制链接等一次性反馈,由设置弹层统一展示) */
  showToast: (text: string, ok?: boolean | null) => void;
  /** MCP 连接状态(null = 尚未扫描) */
  mcpStatus: MCPStatus[] | null;
  /** MCP 扫描/校验错误,同时作为 MCP 编辑弹层的表单校验提示 */
  mcpError: string | null;
  /** 写回 MCP 错误提示(扫描状态归设置弹层持有) */
  setMcpError: (msg: string | null) => void;
  /** 已扫描技能列表 */
  skills: Skill[];
  /** 默认技能目录(始终扫描) */
  defaultSkillDir: string;
  skillError: string | null;
  /** 按最新设置重连/校验 MCP */
  onAutoScan: (full: boolean) => Promise<void>;
  /** 重扫技能目录 */
  onScanSkills: () => Promise<void>;
  /** 选择文件夹(浏览器模式返回 null) */
  onBrowseFolder: () => Promise<string | null>;
  /** 在系统资源管理器中打开目录 */
  onOpenDir: (path: string) => void;
}>();

/** 立即落盘并等写完(后端接着要按磁盘上的新设置重连 MCP) */
const commitNow = async (next: Settings): Promise<void> => {
  await props.onChange(next, 'now');
};

/* ---- MCP 编辑表单草稿 ---- */
interface MCPServerDraft {
  name: string;
  type: 'stdio' | 'http' | 'sse';
  command: string;
  args: string;
  env: string; // KEY=VALUE 每行
  url: string;
  headers: string; // KEY=VALUE 每行
}

const emptyServerDraft = (): MCPServerDraft => ({
  name: '',
  type: 'stdio',
  command: '',
  args: '',
  env: '',
  url: '',
  headers: '',
});

const parseKV = (text: string): Record<string, string> => {
  const out: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf('=');
    if (i > 0) out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  }
  return out;
};

const kvToText = (kv?: Record<string, string>): string =>
  kv ? Object.entries(kv).map(([k, v]) => `${k}=${v}`).join('\n') : '';

const mcpDraft = ref<MCPServerDraft>(emptyServerDraft());
const editingServer = ref<string | null>(null);
const mcpModalOpen = ref(false);

/** MCP 配置刚变更后是否正在重连(用于行内提示与开关禁用) */
const mcpBusy = ref(false);

/**
 * 保存设置后立即让后端按最新配置重连 MCP。
 * 启用/停用、新增、删除都走这里:启停入口只有「MCP」分区一处,切换即生效,
 * 不再需要等定时扫描、也不需要到别处分区再启用一次。
 */
const reconnectMCP = async () => {
  mcpBusy.value = true;
  try {
    await props.onAutoScan(true);
  } finally {
    mcpBusy.value = false;
  }
};

/**
 * MCP 状态列表的安全视图:Go 侧返回 nil / 结构异常时 mcpStatus 可能不是数组,
 * 此时 `.find/.some` 会抛错,而它被模板里的 computed 求值 —— 一旦抛错,整个设置
 * 弹窗的组件更新都会中断(DOM 与状态不再同步,表现为输入框打字/删除没反应)。
 * 所以统一从这里取列表。
 */
const mcpList = computed<MCPStatus[]>(() => (Array.isArray(props.mcpStatus) ? props.mcpStatus : []));

const saveMCPServer = async () => {
  const rawName = mcpDraft.value.name.trim();
  // 名称非必填:留空自动生成(server 名将作为工具名前缀,仅允许字母/数字/下划线/连字符)
  let name = rawName;
  if (!name) {
    let n = 1;
    while (props.draft.mcpServers.some((s) => s.name === `mcp-server-${n}`)) n++;
    name = `mcp-server-${n}`;
  } else if (!/^[a-zA-Z0-9_-]+$/.test(name)) {
    props.setMcpError('server 名称仅支持字母、数字、下划线、连字符(不能包含中文等字符),或留空自动生成');
    return;
  }
  const args = mcpDraft.value.args.split(',').map((s) => s.trim()).filter(Boolean);
  const server: MCPServer = {
    name,
    type: mcpDraft.value.type,
    enabled: true,
  };
  if (mcpDraft.value.type === 'stdio') {
    server.command = mcpDraft.value.command.trim();
    server.args = args;
    const env = parseKV(mcpDraft.value.env);
    if (Object.keys(env).length) server.env = env;
  } else {
    server.url = mcpDraft.value.url.trim();
    const headers = parseKV(mcpDraft.value.headers);
    if (Object.keys(headers).length) server.headers = headers;
  }
  if (mcpDraft.value.type === 'stdio' && !server.command) {
    props.setMcpError('stdio server 需要可执行命令');
    return;
  }
  if (mcpDraft.value.type !== 'stdio' && !server.url) {
    props.setMcpError('http/sse server 需要 URL');
    return;
  }
  const exists = props.draft.mcpServers.some((s) => s.name === name && name !== editingServer.value);
  if (exists) {
    props.setMcpError(`server "${name}" 已存在`);
    return;
  }
  let servers: MCPServer[];
  if (editingServer.value) {
    servers = props.draft.mcpServers.map((s) => (s.name === editingServer.value ? server : s));
  } else {
    servers = [...props.draft.mcpServers, server];
  }
  await commitNow({ ...props.draft, mcpServers: servers });
  mcpDraft.value = emptyServerDraft();
  editingServer.value = null;
  props.setMcpError(null);
  mcpModalOpen.value = false;
  /* 新增/编辑后立即按最新配置连接(工具随连接就绪) */
  await reconnectMCP();
};

const removeMCPServer = async (name: string) => {
  await commitNow({ ...props.draft, mcpServers: props.draft.mcpServers.filter((s) => s.name !== name) });
  /* 删除后重连:后端会摘掉该 server 的旧连接与工具 */
  await reconnectMCP();
};

const toggleMCPServer = async (name: string, enabled: boolean) => {
  const next = { ...props.draft, mcpServers: props.draft.mcpServers.map((s) => (s.name === name ? { ...s, enabled } : s)) };
  /* 先等落盘再重连:后端 RefreshMCP 读的是磁盘上的设置 */
  await commitNow(next);
  await reconnectMCP();
};

const editMCPServer = (s: MCPServer) => {
  editingServer.value = s.name;
  props.setMcpError(null);
  mcpModalOpen.value = true;
  mcpDraft.value = {
    name: s.name,
    type: s.type,
    command: s.command || '',
    args: (s.args || []).join(','),
    env: kvToText(s.env),
    url: s.url || '',
    headers: kvToText(s.headers),
  };
};

const openNewMCP = () => {
  editingServer.value = null;
  mcpDraft.value = emptyServerDraft();
  props.setMcpError(null);
  mcpModalOpen.value = true;
};

/* ---- 内置 MCP server:DeepSeek 网页搜索(进程内运行,不写入 mcpServers) ---- */

/** 内置 server 名(工具全名 mcp__deepseek__search,与 Go 端 builtinmcp.DeepSeekName 一致) */
const BUILTIN_SEARCH_NAME = 'deepseek';

const builtinSearchOn = computed(() => !props.draft.disableBuiltinSearch);
const builtinSearchStatus = computed<MCPStatus | null>(
  () => mcpList.value.find((x) => x.name === BUILTIN_SEARCH_NAME) || null,
);
const builtinStatusClass = computed(() => {
  if (!builtinSearchOn.value) return 'idle';
  const st = builtinSearchStatus.value;
  if (!st) return 'idle';
  return st.status === 'connected' ? 'ok' : st.status === 'error' ? 'err' : 'idle';
});
const builtinStatusText = computed(() => {
  if (!builtinSearchOn.value) return '已停用';
  const st = builtinSearchStatus.value;
  if (!st) return '未连接(保存后自动连接)';
  if (st.status === 'connected') return `已连接 · ${st.toolCount} 个工具`;
  if (st.status === 'error') return st.error || '连接失败';
  return '未连接';
});

const showSearchKey = ref(false);

/** 切换内置搜索:连接/断开由该开关驱动,需要立即重连 */
const toggleBuiltinSearch = async (on: boolean) => {
  await commitNow({ ...props.draft, disableBuiltinSearch: !on });
  await reconnectMCP();
};

/** 搜索密钥:只走 DeepSeek 官方接口(无需服务地址);每次工具调用时读取,改动即时生效(无需重连) */
const updateBuiltinSearchField = (value: string) => {
  const v = value.trim();
  if (props.draft.searchAPIKey === v) return;
  /* 去抖落盘:密钥输入框是输入类字段(连续改会连打十几次 SaveConfig);
   * 关弹窗/切页时 flush 会把最后一次改动写下去 */
  void props.onChange({ ...props.draft, searchAPIKey: v }, 'debounce');
};

/* ---- 第三方 MCP server:AI 绘图(进程内运行;没填密钥时后端不会接入该 server) ---- */

/** 第三方绘图 server 名(工具全名 mcp__draw__draw,与 Go 端 drawmcp.DrawName 一致) */
const DRAW_NAME = 'draw';
const showDrawKey = ref(false);
const toggleDraw = async (on: boolean) => {
  await commitNow({ ...props.draft, disableDraw: !on });
  await reconnectMCP();
};
const showDraw = computed(() => !props.draft.mcpServers.some(s => s.name.trim() === DRAW_NAME));
const drawOn = computed(() => !props.draft.disableDraw && !!props.draft.drawAPIKey.trim());
const drawStatus = computed<MCPStatus | null>(
  () => mcpList.value.find((x) => x.name === DRAW_NAME) || null,
);
const drawStatusClass = computed(() => {
  if (!drawOn.value) return 'idle';
  const st = drawStatus.value;
  if (!st) return 'idle';
  return st.status === 'connected' ? 'ok' : st.status === 'error' ? 'err' : 'idle';
});
const drawStatusText = computed(() => {
  if (props.draft.disableDraw) return '已停用';
  if (!drawOn.value) return '未配置密钥（填写后自动启用）';
  const st = drawStatus.value;
  if (!st) return '未连接（保存后自动连接）';
  if (st.status === 'connected') return `已连接 · ${st.toolCount} 个工具`;
  if (st.status === 'error') return st.error || '连接失败';
  return '未连接';
});

/** 绘图密钥 / 服务地址:一次交互改完才落盘;密钥变了要重连(它决定绘图 server 是否接入) */
const updateDrawField = async (field: 'drawAPIKey' | 'drawBaseURL', value: string) => {
  const v = value.trim();
  if (props.draft[field] === v) return;
  await commitNow({ ...props.draft, [field]: v });
  if (field === 'drawAPIKey') await reconnectMCP();
};

/* MCP 连接统计(服务器启停/连接的唯一入口是「MCP」分区) */
const connectedCount = computed(
  () =>
    props.draft.mcpServers.filter(
      (s) => s.enabled && mcpList.value.some((x) => x.name === s.name && x.status === 'connected')
    ).length + Number(showDraw.value && drawOn.value && drawStatus.value?.status === 'connected')
);

/* ---- 技能目录与技能开关 ---- */

/** 技能:待添加的目录输入框 */
const newSkillDir = ref('');

const loadSkills = async () => {
  await props.onScanSkills();
};

const addSkillDir = async (dir: string) => {
  const d = dir.trim();
  if (!d) return;
  if (props.draft.skillDirs.includes(d)) return;
  await commitNow({ ...props.draft, skillDirs: [...props.draft.skillDirs, d] });
  newSkillDir.value = '';
  await loadSkills();
};

const removeSkillDir = async (d: string) => {
  await commitNow({ ...props.draft, skillDirs: props.draft.skillDirs.filter((x) => x !== d) });
  await loadSkills();
};

const browseSkillDir = async () => {
  const dir = await props.onBrowseFolder();
  if (dir) await addSkillDir(dir);
};

/** 技能启用/停用:写入 disabledSkills(Go 端只停掉索引注入与 use_skill 加载,技能列表照常显示该技能) */
const toggleSkill = (name: string, on: boolean) => {
  const disabled = on
    ? props.draft.disabledSkills.filter((x) => x !== name)
    : props.draft.disabledSkills.includes(name)
      ? props.draft.disabledSkills
      : [...props.draft.disabledSkills, name];
  void props.onChange({ ...props.draft, disabledSkills: disabled }, 'now');
};

/** Esc 分派:设置弹层优先调它 —— MCP 编辑子弹窗开着就只关它,否则由弹层关整个设置面板 */
const handleEsc = (): boolean => {
  if (!mcpModalOpen.value) return false;
  mcpModalOpen.value = false;
  return true;
};
defineExpose({ handleEsc });
</script>

<template>
  <div class="settings-page">
    <div v-if="!showSkills && mcpError" class="hint text-error flex items-center gap-2" role="alert">
      <FelixScene scene="err" class="size-6" />
      <span class="min-w-0 break-words">{{ mcpError }}</span>
    </div>
    <SettingsGroup v-show="!showSkills" title="内置网页搜索" :icon="SearchIcon">
      <div class="mcp-builtin">
        <div class="mcp-row">
          <span class="mcp-status" :class="builtinStatusClass" :title="builtinStatusText"></span>
          <div class="mcp-main">
            <span class="mcp-name">
              DeepSeek 网页搜索
              <span class="mcp-tag">内置</span>
            </span>
            <span class="mcp-sub">{{ builtinStatusText }}</span>
          </div>
          <span v-if="mcpBusy" class="mcp-busy" title="正在按最新设置连接…">
            <span class="proc-spin"></span>
          </span>
          <div class="mcp-ops">
            <label class="switch" :title="mcpBusy ? '正在连接…' : builtinSearchOn ? '点击停用' : '点击启用'">
              <input
                type="checkbox"
                :checked="builtinSearchOn"
                :disabled="mcpBusy"
                aria-label="启用 DeepSeek 网页搜索"
                @change="toggleBuiltinSearch(($event.target as HTMLInputElement).checked)"
              />
              <span></span>
            </label>
          </div>
        </div>
        <div v-if="builtinSearchOn" class="builtin-search">
          <div class="builtin-search-row">
            <label class="builtin-search-label" for="builtin-search-key">
              搜索密钥
              <small>使用 DeepSeek 官方服务，密钥仅保存在本机</small>
            </label>
            <div class="builtin-search-ctrl">
              <span class="pass-field">
                <input
                  id="builtin-search-key"
                  class="qs-input"
                  :type="showSearchKey ? 'text' : 'password'"
                  :value="draft.searchAPIKey"
                  placeholder="sk-…"
                  spellcheck="false"
                  autocomplete="off"
                  @change="updateBuiltinSearchField(($event.target as HTMLInputElement).value)"
                />
                <button
                  class="icon-btn"
                  :title="showSearchKey ? '隐藏密钥' : '显示密钥'"
                  :aria-label="showSearchKey ? '隐藏密钥' : '显示密钥'"
                  @click="showSearchKey = !showSearchKey"
                >
                  <EyeOffIcon v-if="showSearchKey" />
                  <EyeIcon v-else />
                </button>
              </span>
            </div>
          </div>
        </div>
        <p class="hint builtin-search-note">
          搜索密钥与对话密钥独立。搜索工具 <span class="mono">mcp__deepseek__search</span> 默认放行，按成功请求计费（约 5 元 / 1000 次）。
        </p>
      </div>
    </SettingsGroup>
    <SettingsGroup v-show="!showSkills" title="MCP 服务器" :icon="LayersIcon" :note="`已连接 ${connectedCount} / ${draft.mcpServers.length + Number(showDraw && drawOn)}`">
      <template #actions>
        <button class="btn-outline" @click="openNewMCP">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.09" stroke-linecap="round" width="14" height="14"><path d="M12 5v14M5 12h14" /></svg>
          添加服务器
        </button>
      </template>
      <div v-if="showDraw" class="mcp-builtin">
        <div class="mcp-row">
          <span class="mcp-status" :class="drawStatusClass" :title="drawStatusText"></span>
          <div class="mcp-main">
            <span class="mcp-name">
              AI 绘图
              <span class="mcp-tag">第三方</span>
            </span>
            <span class="mcp-sub">{{ drawStatusText }}</span>
          </div>
          <span v-if="mcpBusy" class="mcp-busy" title="正在按最新设置连接…">
            <span class="proc-spin"></span>
          </span>
          <label class="switch" :title="mcpBusy ? '正在连接…' : draft.disableDraw ? '点击启用' : '点击停用'">
            <input type="checkbox" :checked="!draft.disableDraw" :disabled="mcpBusy" @change="toggleDraw(($event.target as HTMLInputElement).checked)" aria-label="启用 AI 绘图" />
            <span></span>
          </label>
        </div>
        <div class="builtin-search">
          <div class="builtin-search-row">
            <label class="builtin-search-label" for="builtin-draw-key">
              绘图密钥
              <small>用于绘图服务，密钥仅保存在本机</small>
            </label>
            <div class="builtin-search-ctrl">
              <span class="pass-field">
                <input
                  id="builtin-draw-key"
                  class="qs-input"
                  :type="showDrawKey ? 'text' : 'password'"
                  :value="draft.drawAPIKey"
                  placeholder="sk-…"
                  spellcheck="false"
                  autocomplete="off"
                  @change="updateDrawField('drawAPIKey', ($event.target as HTMLInputElement).value)"
                />
                <button
                  class="icon-btn"
                  :title="showDrawKey ? '隐藏密钥' : '显示密钥'"
                  :aria-label="showDrawKey ? '隐藏密钥' : '显示密钥'"
                  @click="showDrawKey = !showDrawKey"
                >
                  <EyeOffIcon v-if="showDrawKey" />
                  <EyeIcon v-else />
                </button>
              </span>
            </div>
          </div>
          <div class="builtin-search-row">
            <label class="builtin-search-label" for="builtin-draw-base">
              服务地址
              <small>留空使用默认地址</small>
            </label>
            <div class="builtin-search-ctrl">
              <input
                id="builtin-draw-base"
                class="qs-input"
                :value="draft.drawBaseURL"
                placeholder="https://console-wiregpt.originraft.com"
                spellcheck="false"
                autocomplete="off"
                @change="updateDrawField('drawBaseURL', ($event.target as HTMLInputElement).value)"
              />
            </div>
          </div>
        </div>
        <p class="hint builtin-search-note">
          密钥与对话密钥、搜索密钥互相独立；开启开关并填写密钥后可用，停用会保留配置。工具 <span class="mono">mcp__draw__draw</span> 支持文生图与参考图编辑，按绘图服务的实际用量计费；生成的图片保存在当前对话工作区的 <span class="mono">drawings</span> 目录。
        </p>
      </div>

      <!-- 还没添加任何自定义 server:一句指引 + 现有弹层的同一入口 -->
      <FelixHint v-if="!draft.mcpServers.length" scene="think" title="还没有添加自定义 MCP 服务器"
        detail="可以连接本地程序或远程服务，为 Felix 添加工具。">
        <button class="mt-1 text-link hover:underline" @click="openNewMCP">创建第一个服务器 →</button>
      </FelixHint>
      <div v-if="draft.mcpServers.length" class="mcp-list">
        <div v-for="s in draft.mcpServers" :key="s.name" class="mcp-row">
          <span
            class="mcp-status"
            :class="!s.enabled ? 'idle' : mcpList.find((x) => x.name === s.name)?.status === 'connected' ? 'ok' : mcpList.find((x) => x.name === s.name)?.status === 'error' ? 'err' : 'idle'"
            :title="!s.enabled ? '已停用' : mcpList.find((x) => x.name === s.name)?.status === 'connected' ? `已连接 · ${mcpList.find((x) => x.name === s.name)?.toolCount} 工具` : mcpList.find((x) => x.name === s.name)?.status === 'error' ? '连接失败' : '未连接'"
          ></span>
          <div class="mcp-main">
            <span class="mcp-name">
              {{ s.name }}
              <span class="mcp-tag">{{ s.type }}</span>
            </span>
            <span class="mcp-sub">{{ s.type === 'stdio' ? s.command : s.url }}</span>
          </div>
          <span v-if="mcpBusy" class="mcp-busy" title="正在按最新设置连接…">
            <span class="proc-spin"></span>
          </span>
          <div class="mcp-ops">
            <label class="switch" :title="mcpBusy ? '正在连接…' : s.enabled ? '点击停用' : '点击启用'">
              <input type="checkbox" :checked="s.enabled" :disabled="mcpBusy" @change="toggleMCPServer(s.name, ($event.target as HTMLInputElement).checked)" :aria-label="`启用 ${s.name}`" />
              <span></span>
            </label>
            <button class="icon-btn" title="编辑" :aria-label="`编辑 ${s.name}`" @click="editMCPServer(s)">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="14" height="14"><path d="M17 3.5a2.1 2.1 0 0 1 3 3L8 18.5 3 20l1.5-5L17 3.5Z" /></svg>
            </button>
            <button class="icon-btn" style="color: var(--text-secondary)" title="删除" :aria-label="`删除 ${s.name}`" @click="removeMCPServer(s.name)">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="14" height="14"><path d="M4 7h16M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2M6.5 7l1 13a1 1 0 0 0 1 .9h7a1 1 0 0 0 1-.9l1-13" /></svg>
            </button>
          </div>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup v-show="showSkills" title="技能目录" :icon="FolderIcon">
      <template #actions>
        <button class="btn-outline" :disabled="!defaultSkillDir" @click="() => { if (defaultSkillDir) onOpenDir(defaultSkillDir); }">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" width="13" height="13"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" /></svg>
          打开技能目录
        </button>
      </template>
      <p class="hint">自动扫描各子目录的 <code>SKILL.md</code>，新增或删除技能后会自动更新。</p>
      <div class="skill-dir-row">
        <input
          class="qs-input grow"
          placeholder="技能目录路径"
          v-model="newSkillDir"
          @keydown.enter.prevent="() => void addSkillDir(newSkillDir)"
          spellcheck="false"
        />
        <button class="btn-outline" @click="browseSkillDir">浏览</button>
        <button class="btn-outline" :disabled="!newSkillDir.trim()" @click="() => void addSkillDir(newSkillDir)">添加</button>
      </div>
      <div class="skill-dirs" style="margin-top: 8px">
        <div v-if="defaultSkillDir" class="agent-item">
          <span
            class="agent-desc grow skill-path open"
            :title="`打开文件夹:${defaultSkillDir}`"
            role="button"
            tabindex="0"
            @click="onOpenDir(defaultSkillDir)"
            @keydown.enter.prevent="onOpenDir(defaultSkillDir)"
            @keydown.space.prevent="onOpenDir(defaultSkillDir)"
          >{{ defaultSkillDir }}</span>
          <span class="skill-source-badge default">默认</span>
        </div>
        <div v-if="draft.skillDirs.length === 0" class="hint mt-1.5">未添加自定义技能目录（可选）</div>
        <div v-for="d in draft.skillDirs" :key="d" class="agent-item">
          <span
            class="agent-desc grow skill-path open"
            :title="`打开文件夹:${d}`"
            role="button"
            tabindex="0"
            @click="onOpenDir(d)"
            @keydown.enter.prevent="onOpenDir(d)"
            @keydown.space.prevent="onOpenDir(d)"
          >{{ d }}</span>
          <span class="skill-source-badge user">用户</span>
          <button class="icon-btn" title="移除目录" :aria-label="`移除 ${d}`" @click="() => void removeSkillDir(d)">
            <XSmallIcon />
          </button>
        </div>
      </div>
      <div v-if="skillError" class="hint" style="color: var(--error); margin-top: 6px">{{ skillError }}</div>
    </SettingsGroup>
    <SettingsGroup v-show="showSkills" title="已扫描技能" :icon="SparkIcon" note="关闭后不再提供给模型，仍保留在列表中">
      <FelixHint v-if="!skills?.length" scene="search" title="未扫描到技能" detail="检查技能文件的位置，例如：技能目录 / 我的技能 / SKILL.md。">
        <button v-if="defaultSkillDir" class="mt-1 text-link hover:underline" @click="onOpenDir(defaultSkillDir)">打开默认技能目录 →</button>
      </FelixHint>
      <div v-else>
        <div v-for="s in skills" :key="s.name" class="skill-row">
          <span class="skill-icon">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
              <path v-if="s.source === 'workspace'" d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
              <path v-else d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" />
            </svg>
          </span>
          <div class="skill-main">
            <span class="skill-name">
              {{ s.name }}<span v-if="s.parent" class="skill-parent"> · {{ s.parent }} 的子技能</span>
            </span>
            <span class="skill-desc">{{ s.description || '(无描述)' }}</span>
          </div>
          <span class="group-tag" :class="s.source === 'default' ? 'builtin' : ''">
            {{ s.source === 'workspace' ? '工作区' : s.source === 'default' ? '内置' : '用户' }}
          </span>
          <label class="switch" :title="!draft.disabledSkills.includes(s.name) ? '点击停用' : '点击启用'">
            <input type="checkbox" :checked="!draft.disabledSkills.includes(s.name)" @change="toggleSkill(s.name, ($event.target as HTMLInputElement).checked)" :aria-label="`启用技能 ${s.name}`" />
            <span></span>
          </label>
        </div>
      </div>
    </SettingsGroup>

    <!-- 创建 / 编辑 MCP 服务器弹窗(挂到设置弹层根节点上,不受内容区滚动/隐藏影响) -->
    <Teleport to="#settings-overlay">
      <div v-if="mcpModalOpen" class="overlay" style="z-index: 95" v-dismiss="() => (mcpModalOpen = false)">
        <div class="dialog mcp-dialog" @click.stop>
          <div class="dlg-head">
            <span class="dlg-title">
              <span class="mono">{{ editingServer ? 'EDIT MCP' : 'NEW MCP' }}</span>
              {{ editingServer ? '编辑 MCP server' : '创建 MCP server' }}
            </span>
            <button class="icon-btn" aria-label="关闭" @click="mcpModalOpen = false">
              <XSmallIcon />
            </button>
          </div>
          <div class="dlg-body">
            <div class="dlg-section">
              <div class="dlg-label"><span class="section-no">01</span>基础信息</div>
              <label class="dlg-label sub">服务器名称(留空自动生成;仅限字母数字 _ -)</label>
              <input class="qs-input w100" type="text" placeholder="例如:searxng" v-model="mcpDraft.name" spellcheck="false" />
            </div>
            <div class="dlg-section">
              <div class="dlg-label"><span class="section-no">02</span>传输类型</div>
              <div class="transport-group">
                <button
                  v-for="t in ['stdio', 'http', 'sse'] as const"
                  :key="t"
                  class="chip"
                  :class="{ on: mcpDraft.type === t }"
                  @click="mcpDraft.type = t"
                >
                  {{ t }}
                </button>
              </div>
              <div style="margin-top: 8px">
                <template v-if="mcpDraft.type === 'stdio'">
                  <label class="dlg-label sub">启动命令</label>
                  <input class="qs-input w100 mono" type="text" placeholder="node C:\searxng-mcp\server.js" v-model="mcpDraft.command" spellcheck="false" />
                  <div style="margin-top: 8px">
                    <label class="dlg-label sub">启动参数<span class="hint">逗号分隔,可留空</span></label>
                    <input class="qs-input w100 mono" type="text" placeholder="-y,@modelcontextprotocol/server-filesystem" v-model="mcpDraft.args" spellcheck="false" />
                  </div>
                </template>
                <template v-else>
                  <label class="dlg-label sub">{{ mcpDraft.type === 'http' ? '端点 URL' : 'SSE 端点 URL' }}</label>
                  <input class="qs-input w100 mono" type="text" placeholder="https://example.com/mcp" v-model="mcpDraft.url" spellcheck="false" />
                </template>
              </div>
            </div>
            <div class="dlg-section">
              <details class="adv">
                <summary>高级选项</summary>
                <div class="adv-body">
                  <template v-if="mcpDraft.type === 'stdio'">
                    <div>
                      <div class="dlg-label sub">环境变量</div>
                      <textarea class="qs-input w100 mono" rows="3" placeholder="每行 KEY=VALUE" v-model="mcpDraft.env" spellcheck="false" />
                    </div>
                  </template>
                  <template v-else>
                    <div>
                      <div class="dlg-label sub">请求头</div>
                      <textarea class="qs-input w100 mono" rows="3" placeholder="每行 KEY=VALUE,如 Authorization=Bearer xxx" v-model="mcpDraft.headers" spellcheck="false" />
                    </div>
                  </template>
                </div>
              </details>
            </div>
            <div v-if="!showSkills && mcpError" class="hint" style="color: var(--error); margin-bottom: 8px">{{ mcpError }}</div>
          </div>
          <div class="dlg-foot">
            <button class="btn-ghost" @click="mcpModalOpen = false">取消</button>
            <button class="btn-solid" @click="saveMCPServer">
              {{ editingServer ? '保存修改' : '创建并连接' }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>
