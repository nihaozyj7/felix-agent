/* 输入框 `/` 指令表。
 *
 * 指令 = 一段预置的用户消息模板:选中后把模板填进输入框(用户可再补充说明后发送),
 * 不自动发送。模板本身是「用户消息」而不是 system prompt 片段,所以留在这里,
 * 不放进 prompts/default.md(那是 system prompt 的分段存储,会被注入每一轮)。
 *
 * 两条命令生成或维护的 AGENTS.md 才是每轮常驻的 system 前缀。
 */

export interface SlashCommand {
  /** 命令名(不含 /),输入框里敲它 */
  key: string;
  /** 浮层里的标题 */
  label: string;
  /** 浮层里的一行说明(说清它要做什么) */
  desc: string;
  /** 选中后填进输入框的提示词 */
  prompt: string;
}

// 两条用户消息共用同一套产物要求；这段说明本身不直接注入 system。
const workspaceGuide = `依据项目说明、实际入口和现行约定，用简短段落或列表按以下顺序组织：
- ## 项目概况：用几句话说明项目用途、主要功能和关键技术。
- ## 快速导航：按常见任务列出关键入口、模块或文档的相对路径和职责。
- ## 项目规范：提炼长期约定、易漏的联动和验证方式，区分必须与建议，注明适用条件和例外。
- ## 用户要求：放在文件末尾，仅供用户手写。`;

export const SLASH_COMMANDS: SlashCommand[] = [
  {
    key: 'init',
    label: '初始化 AGENTS.md',
    desc: '整理项目概况、导航和规范，预留用户要求',
    prompt: `请仅在当前工作区根目录以仅新建模式创建 AGENTS.md。已存在（含空文件）则停止并建议用 /update，无法确认文件状态或项目用途时先询问。

${workspaceGuide}

只写已核实的信息。最后一节只写标题，正文留空。`,
  },
  {
    key: 'update',
    label: '更新 AGENTS.md',
    desc: '更新项目概况、导航和规范，原样保留用户要求',
    prompt: `请只更新当前工作区根目录的 AGENTS.md。先读取磁盘最新内容，不存在则停止并建议用 /init，无法读取则说明原因并停止。

${workspaceGuide}

从“## 用户要求”标题到文件末尾原样保留，包括空行、格式和子标题。缺少该节时在末尾追加空标题。
其余部分只做必要更新，保留未提交的编辑和人工约定。实现与约定冲突时保留原文并询问。写入前若文件变化，重新读取并核对差异。`,
  },
];

/** 按已输入的命令名前缀过滤(空串返回全部) */
export function filterSlashCommands(query: string): SlashCommand[] {
  const q = query.trim().toLowerCase();
  if (!q) return SLASH_COMMANDS;
  return SLASH_COMMANDS.filter((c) => c.key.toLowerCase().startsWith(q) || c.label.toLowerCase().includes(q));
}
