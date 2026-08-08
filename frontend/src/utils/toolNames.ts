/** 工具内部名 → 用户可读中文名(工具条/弹窗/确认框展示用,用户看不懂内部标识符) */

const TOOL_LABELS: Record<string, string> = {
  list_dir: '列出目录',
  read_file: '读取文件',
  write_file: '写入文件',
  replace_in_file: '替换内容',
  multi_edit: '批量编辑',
  delete_range: '删除段落',
  move_file: '移动文件',
  glob: '搜索文件',
  grep: '搜索文本',
  remember: '记住',
  forget: '忘记',
  use_skill: '加载技能',
  show_files: '展示文件',
  run_command: '执行命令',
  run_js: '执行JS',
  read_background: '读后台任务',
  kill_background: '终止后台任务',
  wait_background: '等待后台任务',
};

/**
 * 把工具内部名转为展示名:
 *   - 内置工具查中文映射表
 *   - MCP 工具(mcp__server__tool)显示为「server / tool」,去掉 mcp__ 前缀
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
      return `${server} / ${tool}`;
    }
    return rest;
  }
  return name;
}

/** 各内置工具参数 key → 中文标签(授权窗口可读化展示) */
const TOOL_ARG_LABELS: Record<string, Record<string, string>> = {
  run_command: { command: '命令', purpose: '用途', impact: '可能后果', timeout: '超时(秒)', background: '后台启动' },
  replace_in_file: { path: '文件路径', old: '原文本', new: '新文本', replace_all: '全部替换' },
  multi_edit: { path: '文件路径', edits: '编辑项列表' },
  delete_range: { path: '文件路径', start_anchor: '起始行锚', end_anchor: '结束行锚', inclusive: '包含锚行' },
  move_file: { source_path: '源路径', destination_path: '目标路径' },
  glob: { pattern: '模式', dir: '目录' },
  write_file: { path: '文件路径', content: '内容' },
  read_file: { path: '文件路径', line_from: '起始行号', line_to: '结束行号', offset: '字符偏移', limit: '字符数' },
  list_dir: { path: '目录' },
  grep: { pattern: '关键字', dir: '目录' },
  remember: { note: '记忆内容' },
  forget: { keyword: '关键字' },
  use_skill: { skill: '技能名' },
  show_files: { paths: '文件列表', group: '分组', intro: '介绍' },
  run_js: { code: '代码', timeout: '超时(秒)' },
  read_background: { task_id: '任务id', offset: '偏移', filter: '过滤正则' },
  kill_background: { task_id: '任务id' },
  wait_background: { task_id: '任务id', timeout: '超时(秒)' },
};

const MAX_ARG_VALUE = 200;

/** 把工具参数 JSON 格式化为可读的「标签: 值」行(未知 key 保留原名) */
export function formatToolArgs(tool: string, args: string): { label: string; value: string }[] {
  let obj: Record<string, unknown> = {};
  try {
    obj = JSON.parse(args || '{}');
  } catch {
    return [{ label: '参数', value: args || '(无)' }];
  }
  const labels = TOOL_ARG_LABELS[tool] || {};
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
