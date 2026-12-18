/* 输入框 `/` 指令表。
 *
 * 指令 = 一段预置的用户消息模板:选中后把模板填进输入框(用户可再补充说明后发送),
 * 不自动发送。模板本身是「用户消息」而不是 system prompt 片段,所以留在这里,
 * 不放进 prompts/default.md(那是 system prompt 的分段存储,会被注入每一轮)。
 *
 * 两条指令都按本软件自己的「文档维护」口径写提示词:只写代码里读不到的
 * (模块职责一行、能阻止未来一次错误的约束、用户的明确要求),不复述实现细节;
 * AGENTS.md 会每轮注入 system prompt,所以模板要求控制体量,超长内容拆到 docs/ 并留索引。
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
    prompt: `请为当前工作区初始化项目规范文档 AGENTS.md。这份文件会每轮注入 system prompt,越短越省 token、越不容易稀释重点——总量目标 6~8KB,超过约 8KB 就把细节拆到 docs/ 并在 AGENTS.md 留索引。

步骤:
1. 先找命令与结构的真凭据:README / CONTRIBUTING、package.json 的 scripts、go.mod / Makefile / justfile / pyproject / Cargo.toml、CI 配置等。以 CI 里真正被执行的命令为准,README 常过期。
2. 只看入口文件与少量核心文件把握「入口 → 核心 → 外围」的结构,不整仓通读,不为熟悉就 dump 大文件。
3. 在工作区根目录写 AGENTS.md,只写「代码里读不到、且能阻止未来一次错误决策」的内容:
   - 项目一句话 + 技术栈与运行形态;
   - 真实命令(构建、测试、静态检查、只跑单个用例),标明哪些只是交付/发布前才跑,不要把全部 e2e/脚本清单铺进来(长清单放 docs/ 并留一行索引);
   - 结构索引:每个模块/目录一行职责 + 不能违反的硬约束(如路径安全、不可逆操作禁令);
   - 容易踩的坑:只留「踩过一次就可能再踩」的结论(现象 + 根因 + 正确做法),一处一句,不复述代码;
   - 约定只写无法从代码看出的(命名/注释语言/提交格式/版本号规则等)。
4. 不要写进 AGENTS.md:
   - 实现细节、函数/字段说明、历史改动记录、能从代码或测试直接读出的内容;
   - 「要小心/要简洁」这类泛化行为期望(系统提示与工具说明里已有);
5. 写完前检查篇幅:超过约 8KB(中文约 4000 字)时,把架构、模块细节、长命令清单、长篇踩坑记录拆到 docs/ 下独立文件,AGENTS.md 只留一行索引(如「改前端先读 docs/frontend.md」)。
6. 写完回报:AGENTS.md 的路径与大小(字节数)、其中每条命令的依据(哪个脚本/CI 步骤),以及拆出去了哪些文档、留了哪些索引。`,
  },
  {
    key: 'update',
    label: '更新 AGENTS.md',
    desc: '对照代码核对现有 AGENTS.md,去掉腐烂内容、补上缺的约束',
    prompt: `请核对并更新当前工作区的 AGENTS.md,让它与代码现状一致,同时控制篇幅(目标 6~8KB,超过约 8KB 应拆分)。

步骤:
1. 读 AGENTS.md 全文并查看实际大小;超过约 8KB(或明显偏长)时,先规划把哪几类细节迁到 docs/ 下独立文件、AGENTS.md 只留索引。
2. 列出它断言的事实:命令、路径、文件清单、版本号、覆盖率/条数这类数字、模块职责。逐条回到代码与构建脚本核对,不凭印象:命令是否还能跑、文件是否还存在、数字是否过期、模块职责是否已漂移。
3. 只保留「代码里读不到、且能阻止未来一次错误决策」的内容:
   - 复述实现细节、模块内部流程、历史过程记录与「要小心/要简洁」类行为期望 → 删除;
   - 已失效的旧约束/命令/版本号/已改名路径 → 直接改掉或删除,不追加勘误、不写「已废弃」备注;
   - 把只在交付/发布前才跑的「必跑」命令标明真实触发条件,避免模型把每次小改动都当发布;
   - 已经由系统提示/工具说明承载的通用工具用法、任务清单 plan.md 约定 → 不写进 AGENTS.md。
4. 代码里出现了 AGENTS.md 没记、而未来会导致一次错误决策的约束(非显然的取舍、平台限制、历史教训),补进去;每条一行说清结论与理由,不复述代码。
5. 若精简后仍超过约 8KB,把长篇架构、模块踩坑、长命令清单拆到 docs/ 下独立文件,AGENTS.md 留指针。
6. 写完回报:改了哪几条、每条依据(哪个文件/命令)、删掉或迁到哪个 docs 文件,以及最终的 AGENTS.md 大小。`,
  },
];

/** 按已输入的命令名前缀过滤(空串返回全部) */
export function filterSlashCommands(query: string): SlashCommand[] {
  const q = query.trim().toLowerCase();
  if (!q) return SLASH_COMMANDS;
  return SLASH_COMMANDS.filter((c) => c.key.toLowerCase().startsWith(q) || c.label.toLowerCase().includes(q));
}
