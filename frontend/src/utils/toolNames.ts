/** 工具内部名 → 用户可读中文名(工具条/弹窗/确认框展示用,用户看不懂内部标识符) */

const TOOL_LABELS: Record<string, string> = {
  list_dir: '列出目录',
  read_file: '读取文件',
  write_file: '写入文件',
  grep: '搜索文本',
  remember: '记住',
  forget: '忘记',
  use_skill: '加载技能',
  show_files: '展示文件',
  run_command: '执行命令',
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
