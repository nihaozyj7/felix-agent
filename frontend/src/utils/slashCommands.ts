/* 输入框 `/` 指令表。
 *
 * 指令 = 一段预置的用户消息模板:选中后把模板填进输入框(用户可再补充说明后发送),
 * 不自动发送。模板本身是「用户消息」而不是 system prompt 片段,所以留在这里,
 * 不放进 prompts/default.md(那是 system prompt 的分段存储,会被注入每一轮)。
 *
 * 两条指令都按本软件自己的「文档维护」口径写提示词:只写代码里读不到的
 * (模块职责一行、能阻止未来一次错误的约束、用户的明确要求),不复述实现细节。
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

export const SLASH_COMMANDS: SlashCommand[] = [
  {
    key: 'init',
    label: '初始化 AGENTS.md',
    desc: '扫一遍当前工作区,产出项目规范文档 AGENTS.md',
    prompt: `请为当前工作区初始化项目规范文档 AGENTS.md。

步骤:
1. 先找命令与结构的真凭据:README / CONTRIBUTING、package.json 的 scripts、go.mod / Makefile / justfile / pyproject / Cargo.toml、CI 配置等。以 CI 里真正被执行的命令为准,README 常过期。
2. 只看入口文件与少量核心文件把握「入口 → 核心 → 外围」的结构,不整仓通读,不为熟悉就 dump 大文件。
3. 在工作区根目录写 AGENTS.md,只写「代码里读不到」的内容:
   - 项目一句话 + 技术栈与运行形态;
   - 真实命令(构建、测试、静态检查、只跑单个用例),标明哪条是交付前必跑;
   - 结构索引:每个模块/目录一行职责,写清不能违反的约束,而不是复述实现;
   - 约定(命名、注释语言、错误处理风格、前端写法)与容易踩的坑(踩过一次就记住的那种);
   - 不写「要小心/要简洁」这类行为期望,不写能从代码直接读出的实现细节。
4. 写完回报:AGENTS.md 的路径、其中每条命令的依据(哪个脚本/CI 步骤),以及你判断需要长期记住的坑。`,
  },
  {
    key: 'update',
    label: '更新 AGENTS.md',
    desc: '对照代码核对现有 AGENTS.md,去掉腐烂内容、补上缺的约束',
    prompt: `请核对并更新当前工作区的 AGENTS.md,让它与代码现状一致。

步骤:
1. 读 AGENTS.md 全文,列出它断言的事实:命令、路径、文件清单、版本号、覆盖率/条数这类数字、模块职责。
2. 逐条回到代码与构建脚本核对,不凭印象:命令是否还能跑、文件是否还存在、数字是否过期、模块职责是否已漂移。
3. 只保留「代码里读不到的」内容;复述实现细节与行为期望的段落删掉;已失效的直接改掉,不追加勘误、不写「已废弃」备注。
4. 代码里出现了 AGENTS.md 没记、而未来会导致一次错误决策的约束(非显然的取舍、平台限制、历史教训),补进去。
5. 写完回报:改了哪几条、每条的依据(哪个文件/命令),以及你判断不用改的条目。`,
  },
];

/** 按已输入的命令名前缀过滤(空串返回全部) */
export function filterSlashCommands(query: string): SlashCommand[] {
  const q = query.trim().toLowerCase();
  if (!q) return SLASH_COMMANDS;
  return SLASH_COMMANDS.filter((c) => c.key.toLowerCase().startsWith(q) || c.label.toLowerCase().includes(q));
}
