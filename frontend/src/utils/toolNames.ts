/** 工具内部名 → 用户可读中文名(工具条/弹窗/确认框展示用,用户看不懂内部标识符)
 *  仅作兜底:启动时会用 Go 端 App.ToolLabelSets 下发的表覆盖(见 applyToolLabelSets),
 *  纯浏览器预览模式下没有后端,才依赖这里的内容 */
let TOOL_LABELS: Record<string, string> = {
  ls: '列出目录',
  read: '读取文件',
  write: '写入文件',
  edit: '编辑文件',
  glob: '搜索文件',
  grep: '搜索文本',
  memory: '记忆',
  use_skill: '加载技能',
  show_files: '展示文件',
  ask_user: '向你提问',
  // 命令执行工具的显示名:真实工具名随本机 shell 变化,后端下发为准,这里是兜底
  pwsh: '执行命令',
  powershell: '执行命令',
  cmd: '执行命令',
  sh: '执行命令',
  run_command: '执行命令',
  background: '后台任务',
  view_image: '读图',
  view_video: '看视频',
  web_fetch: '网页抓取',
  screenshot: '页面截图',
  desktop: '操作桌面',
};

/** MCP 服务名 → 中文名(仅兜底:启动时由 Go 端下发覆盖) */
const MCP_SERVER_LABELS: Record<string, string> = {
  deepseek: '深度求索',
};

/** MCP 服务名 → { 工具名: 中文名 }(仅兜底:启动时由 Go 端下发覆盖) */
const MCP_TOOL_LABELS: Record<string, Record<string, string>> = {
  deepseek: { search: '网页搜索' },
};

/** Go 端下发的工具显示名数据(App.ToolLabelSets 的返回值) */
export interface ToolLabelSetsPayload {
  builtin?: Record<string, string>;
  mcpServers?: Record<string, string>;
  mcpTools?: Record<string, Record<string, string>>;
  /** 命令执行工具的名字 = 本机 shell 名(pwsh / powershell / cmd / sh) */
  shell?: string;
}

/** 命令执行工具的当前名字(启动时由后端下发;浏览器预览模式下回落 'pwsh') */
let SHELL_TOOL = 'pwsh';

/** 命令执行工具的所有已知名字(含历史对话里的旧名)。 */
const SHELL_TOOL_ALIASES = new Set(['run_command', 'pwsh', 'powershell', 'cmd', 'sh']);

/** 后端下发的本机 shell 名(命令工具的当前工具名) */
export function shellToolName(): string {
  return SHELL_TOOL;
}

/**
 * 把「命令执行工具」的各种名字归一化为 run_command:
 * 工具名随本机 shell 变化(pwsh/powershell/cmd/sh),而参数标签、摘要文案、
 * 权限设置等表按同一个 key 查,分散判断必然漏改。
 */
export function canonicalTool(name: string): string {
  return SHELL_TOOL_ALIASES.has(name) ? 'run_command' : name;
}

/**
 * 用 Go 端下发的表覆盖本地兜底映射:工具中文名的单一来源在后端(tool_labels.go),
 * 两处各自硬编码容易漂移(后端新增工具、前端漏改),因此启动时以后端为准。
 */
export function applyToolLabelSets(sets: ToolLabelSetsPayload | null | undefined): void {
  if (!sets) return;
  if (sets.shell) SHELL_TOOL = sets.shell;
  if (sets.builtin) TOOL_LABELS = { ...TOOL_LABELS, ...sets.builtin };
  if (sets.mcpServers) Object.assign(MCP_SERVER_LABELS, sets.mcpServers);
  if (sets.mcpTools) {
    for (const [server, tools] of Object.entries(sets.mcpTools)) {
      MCP_TOOL_LABELS[server] = { ...(MCP_TOOL_LABELS[server] || {}), ...tools };
    }
  }
}

/**
 * 把工具内部名转为展示名:
 *   - 内置工具查中文映射表
 *   - MCP 工具(mcp__server__tool)显示为「服务 / 工具」,内置服务的服务名与工具名同样中文化
 *   - 未知名称原样返回
 */
export function toolLabel(name: string): string {
  if (!name) return name;
  if (TOOL_LABELS[name]) return TOOL_LABELS[name];
  if (name.startsWith('mcp__')) {
    const rest = name.slice('mcp__'.length);
    const i = rest.indexOf('__');
    if (i > 0) {
      const server = rest.slice(0, i);
      const tool = rest.slice(i + 2);
      const serverLabel = MCP_SERVER_LABELS[server] || server;
      const toolLabelText = MCP_TOOL_LABELS[server]?.[tool] || tool;
      return `${serverLabel} / ${toolLabelText}`;
    }
    return rest;
  }
  return name;
}

/** 各内置工具参数 key → 中文标签(授权窗口可读化展示) */
const TOOL_ARG_LABELS: Record<string, Record<string, string>> = {
  run_command: {
    command: '命令',
    timeout: '超时(秒)',
    background: '后台启动',
    workdir: '工作目录',
  },
  write: { path: '文件路径', content: '内容' },
  edit: { path: '文件路径', old: '原文', new: '新内容', replace_all: '全部替换' },
  glob: { pattern: '模式', dir: '目录' },
  read: { path: '文件路径', start_line: '起始行号', end_line: '结束行号' },
  ls: { path: '目录' },
  grep: { pattern: '关键字', dir: '目录' },
  memory: { action: '操作(add/remove)', scope: '范围(project/global)', note: '记忆内容', keyword: '关键字' },
  use_skill: { skill: '技能名' },
  show_files: { files: '要交付的文件', group: '分组标题', intro: '交付说明' },
  background: { action: '操作(read/wait/kill)', task_id: '任务id', offset: '偏移', filter: '过滤正则', timeout: '超时(秒)' },
  view_image: { path: '图片路径', prompt: '看图提示词' },
  view_video: { path: '视频路径', images: '帧图片', interval: '帧间隔(秒)', fps: '抽帧帧率', prompt: '看视频提示词' },
  web_fetch: { url: '网址', maxChars: '字数上限', mode: '抓取方式' },
  screenshot: {
    url: '页面地址',
    path: '本地文件',
    html: '内联 HTML',
    baseDir: '资源基准目录',
    viewports: '视口列表',
    fullPage: '整页截图',
    maxHeight: '高度上限',
    prompt: '自检问题',
  },
  desktop: {
    action: '动作',
    hwnd: '窗口句柄',
    pid: '进程 id',
    x: '横坐标',
    y: '纵坐标',
    to_x: '终点横坐标',
    to_y: '终点纵坐标',
    button: '鼠标键',
    double: '双击',
    text: '输入文本',
    keys: '按键序列',
    title: '窗口标题',
    filter: '窗口过滤',
    gone: '等窗口消失',
    force: '超时强杀',
    path: '程序路径',
    args: '启动参数',
    workdir: '工作目录',
    timeout: '超时(秒)',
    prompt: '看图问题',
    all: '含隐藏窗口',
  },
  'mcp__deepseek__search': {
    query: '搜索词',
    count: '返回条数',
    ori_question: '原始问题',
    need_content: '返回正文',
  },
};

/** 单个参数 key 的中文标签(未知 key 原样返回),供需要自行拆分布局的组件使用 */
export function toolArgLabel(tool: string, key: string): string {
  return (TOOL_ARG_LABELS[canonicalTool(tool)] || {})[key] || key;
}

const MAX_ARG_VALUE = 200;

/** 把工具参数 JSON 格式化为可读的「标签: 值」行(未知 key 保留原名) */
export function formatToolArgs(tool: string, args: string): { label: string; value: string }[] {
  let obj: Record<string, unknown> = {};
  try {
    obj = JSON.parse(args || '{}');
  } catch {
    return [{ label: '参数', value: args || '(无)' }];
  }
  const labels = TOOL_ARG_LABELS[canonicalTool(tool)] || {};
  const rows: { label: string; value: string }[] = [];
  for (const [k, v] of Object.entries(obj)) {
    let value: string;
    if (Array.isArray(v)) value = (v as unknown[]).map(String).join(', ');
    else if (typeof v === 'object' && v !== null) value = JSON.stringify(v);
    else value = String(v);
    if (value.length > MAX_ARG_VALUE) value = value.slice(0, MAX_ARG_VALUE) + '…';
    rows.push({ label: labels[k] || k, value });
  }
  if (rows.length === 0) rows.push({ label: '参数', value: '(无)' });
  return rows;
}
