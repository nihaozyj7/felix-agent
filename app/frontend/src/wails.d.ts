/**
 * Wails v2 runtime 类型声明。
 * 在 WebView2(Wails 环境)中注入 window.runtime 与 window.go;
 * 纯浏览器模式(普通 vite dev)下两者都不存在,代码需做可选判断。
 */
import type {
  ClipboardAttachments,
  DroppedPaths,
  MCPServer,
  MobileWebStatus,
  PathInspect,
  PickedImage,
  PromptInfo,
  Settings,
  Skill,
  TextPreview,
  ThinkingCaps,
} from './types';

export interface WailsToolCall {
  id: string;
  type: string;
  function: { name: string; arguments: string };
}

export interface WailsChatMessage {
  files?: { path: string; isDir?: boolean }[];
  role: 'user' | 'assistant' | 'system' | 'tool';
  content: string;
  /** assistant 消息发起的工具调用(仅「继续」续跑携带已完成的工具轮次时用) */
  toolCalls?: WailsToolCall[];
  /** tool 消息所属的调用 id,与对应 assistant 的 toolCalls[].id 配对 */
  toolCallId?: string;
}

export interface WailsStreamRequest {
  permissionMode?: 'ask' | 'auto' | 'yolo';
  loopMode?: boolean;
  loopTask?: string;
  loopCheckpoint?: string;
  loopOriginal?: string;
  loopGuides?: string[];
  prompt: string;
  history: WailsChatMessage[];
  model: string;
  convId: string;
  requestId: string;
  thinking: string;
  /** 模型上下文窗口上限(按模型表解析 auto 后传入;0 = Go 端兜底默认) */
  maxContextTokens: number;
  /** 输出上限(tokens;0 = 不注入 max_tokens,由模型自行决定输出长度) */
  maxOutputTokens?: number;
  /** 早期对话已压缩为摘要:Go 端直接复用,避免重复压缩(与 Conversation.compacted 对应) */
  compactedSummary?: string;
  compactedCount?: number;
  /** 本次请求附加的图片(本地路径;Go 端按模型是否支持图片决定直发/落临时目录) */
  images?: { path: string; name: string }[];
  /** 本次请求附加的视频(本地路径;Go 端按模型是否支持视频决定抽帧直发/落临时目录) */
  /** 本次请求附加的文件与文件夹(本地路径;Go 端只把路径清单前置进 prompt) */
  files?: { path: string; name: string; isDir: boolean }[];
}

export interface WailsUsage {
  promptTokens: number;
  completionTokens: number;
  cacheHitTokens: number;
  cacheMissTokens: number;
  reasoningTokens: number;
}

/** Go 端 runtime.EventsEmit("chat:stream", ...) 的事件载荷。
 * 段事件协议:think_begin/think_delta/think_end、text_begin/text_delta/text_end 表达
 * 消息内容的有序段结构(每轮独立思考/正文段);tool_begin 幂等占位 + tool_result 更新;
 * 所有事件带全局 seq(单调递增),前端据此对事件日志排序/重放。 */
export interface WailsStreamEvent {
  kind:
    | 'start'
    | 'think_begin'
    | 'think_delta'
    | 'think_end'
    | 'text_begin'
    | 'text_delta'
    | 'text_end'
    | 'arg_delta' // 模型输出的工具参数字符数(前端只用来算实时速度,不进段模型)
    | 'tool_begin'
    | 'tool_progress' // 流式文件路径预览或压缩进度，不终结工具段
    | 'tool_result'
    | 'tool_ask'
    | 'tool_form'
    | 'usage' // 每轮工具调用结束,模型返回的具体用量(前端实时累加会话统计)
    | 'loop_detected'
    | 'context_compacted'
    | 'model_switched' // agent:运行中切换的模型已在下一次请求生效
    | 'guidance' // agent:用户投递的引导已被并入模型本次请求
    | 'guidance_lost' // agent:引导没赶上下一次请求，前端保留待手动投递
    | 'model_retry' // agent:模型调用失败,正在自动重试
    | 'rollback' // agent:某次流式尝试失败,回滚该次尝试已推送的段(segIds)
    | 'ctx_budget' | 'done'
    | 'error';
  /** 事件全局序号(Go 端 emitStream 统一分配,单调递增) */
  seq?: number;
  /** 段 id(think/text 段:think-<round>-<n> / text-<round>) */
  segId?: string;
  /** rollback:本次失败尝试已推送的段 id(think/text 段 id 与工具 callId) */
  segIds?: string[];
  convId: string;
  requestId: string;
  model?: string;
  /** 段增量(think_delta / text_delta) */
  delta?: string;
  /** arg_delta:本次到达的工具参数字符数(它同样是模型的输出 token,算进实时速度) */
  chars?: number;
  /** done:全部轮次正文拼接(段间 --- 分隔,持久化兼容) */
  content?: string;
  /** done:全部轮次思考拼接 */
  thinkContent?: string;
  error?: string;
  usage?: WailsUsage;
  firstMs?: number;
  totalMs?: number;
  /** done/error:本轮收尾时还没被消费的引导全文。桌面端按已确认的 guidanceId 核销。 */
  lostGuidance?: string[];
  guidanceId?: string;
  /* agent 工具调用字段 */
  callId?: string;
  tool?: string;
  loopReport?: string;
  args?: string;
  previewPath?: string; // tool_progress: 先于完整参数到达的文件路径
  /** tool_ask:本次需要确认的原因(空/缺省 = 普通确认)。取值:
   *  `critical:<具体原因>` / `shell` / `external` / `outside` / `outsideRead` / `ask` / `always` */
  permissionReason?: string;
  toolLabel?: string;
  result?: string;
  round?: number;
  /* context_compacted 事件字段(A1:摘要复用回写) */
  summary?: string;
  coveredCount?: number;
  /* tool_progress 事件字段(压缩过程进度:虚拟工具卡片) */
  compactPhase?: string;
  compactDone?: number;
  compactTotal?: number;
  /** 本条进度是一条过程日志(result 是日志行文本,不是阶段文案) */
  compactLog?: boolean;
  /** 静默事件:照常推送(可用于更新状态栏进度),但不要弹提示条 */
  silent?: boolean;
  /* ctx_budget 事件字段:本轮真实预算口径(状态栏阈值刻度与后端一致) */
  ctxLimit?: number;
  ctxFixed?: number;
  ctxBudget?: number;
  /* 触发压缩的窗口占用 token(窗口 × 阈值%,含固定开销):状态栏据此把刻度画在设置值上 */ ctxTrigger?: number;
  ctxEst?: number;
  ctxPressure?: number;
  /* 工具结果附件(show_files / 变更文件展示) */
  attachments?: WailsAttachment[];
}

export interface WailsAttachment {
  path: string;
  name: string;
  size: number;
  group?: string;
  intro?: string;
}

export interface WailsMetaResult {
  title: string;
  summary: string;
  error: string;
}

export interface WailsModelListRequest {
  baseURL: string;
  apiKey: string;
}

export interface WailsModelListResult {
  models: string[];
  error: string;
}

/* ---- agent / 工作区 / MCP / 版本 ---- */

export interface WailsMCPStatus {
  name: string;
  type: string;
  enabled: boolean;
  status: 'disabled' | 'connected' | 'error';
  error: string;
  toolCount: number;
  tools: { name: string; rawName: string; description: string; readOnly: boolean }[];
}

export interface WailsWorkspaceOpenResult {
  convId: string;
  path: string;
  error: string;
}

/** 「打开工作区」的一种方式(资源管理器 / 探测到的 IDE) */
export interface WailsWorkspaceOpener {
  id: string;
  name: string;
  kind: 'explorer' | 'ide';
}

export interface WailsCommitResult {
  hash: string;
  committed: boolean;
  ok: boolean;
  message: string;
  /** 本轮对话的文件变更(无改动/首次提交时为 null) */
  diff?: WailsWorkspaceDiff | null;
}

export interface WailsFileDiff {
  path: string;
  added: number;
  removed: number;
  diff: string;
  truncated: boolean;
  /** 未生成 diff 的原因(文件过大 / 变更过多);有值时 diff 为空 */
  note?: string;
}

export interface WailsWorkspaceDiff {
  files: WailsFileDiff[];
  /** 变更文件总数(含只列名、未生成 diff 的) */
  total: number;
  /** 因体积/数量上限未生成 diff 的文件数 */
  skipped?: number;
}

/** 删除对话时工作区的影响评估(与 Go 端 WorkspaceDeleteImpact 对应) */
export interface WailsWorkspaceDeleteImpact {
  /** 工作区路径(未登记时为空) */
  path: string;
  /** 是否为应用自动创建的内置工作区(删除会连带删掉文件夹) */
  managed: boolean;
  /** 是否仍被其它对话复用(只移除登记,不删文件) */
  shared: boolean;
  /** 文件数量(达到统计上限时按上限计) */
  files: number;
  /** 子目录数量(不含工作区根) */
  dirs: number;
  /** 条目过多,统计提前结束 */
  truncated: boolean;
}

/** 「转为永久对话」的结果(与 Go 端 WorkspacePromoteResult 对应) */
export interface WailsWorkspacePromoteResult {
  /** 转换后的工作区路径(失败为空) */
  path: string;
  /** 失败原因(成功为空) */
  error: string;
}

/** 只回退工作区代码到指定版本(对话截断由前端按消息处理) */
export interface WailsRevertCodeResult {
  hash: string;
  ok: boolean;
  error: string;
  /** 本次写回的已跟踪文件数 */
  restored: number;
  /** 本次删除的已跟踪文件数(目标版本里没有) */
  deleted: number;
  /** 回退前的版本引用(refs/felix/pre-revert/<ts>),可用于反悔 */
  safeRef: string;
}

/** 对话快照(磁盘 %AppData%\Felix\conversations\<convId>.json 的镜像,消息正文持久化用) */
export interface WailsConvSnapshot {
  convId: string;
  title: string;
  summary: string;
  time: string;
  messages: unknown; // 前端 ChatMessage[]
}

/** 后台任务(命令工具 background:true 启动的长驻进程)的展示快照 */
export interface WailsBgTask {
  id: string;
  command: string;
  pid: number;
  /** 是否仍在运行 */
  running: boolean;
  /** 退出码(仅 running=false 时有意义) */
  exitCode: number;
  /** 启动时刻(unix 毫秒),前端据此算已运行时长 */
  startedMs: number;
  /** 状态展示文本(运行中(pid…,已运行…)/已退出(退出码 N)) */
  status: string;
}

/** 任务面板里的一条任务(工作区 plan.md 的 `- [ ] R1: …` 行) */
export interface WailsPlanTask {
  /** 任务编号(如 R1);模型没写编号时是序号 */
  id: string;
  /** 行为变化(一句话) */
  text: string;
  /** 验证方式(空 = 未写) */
  verify: string;
  /** 依赖(空 = 未写;`-` 表示无依赖) */
  dep: string;
  /** 是否已勾选完成 */
  done: boolean;
}

/** 协同面板:一条信箱消息 */
export interface WailsCollabMsg {
  id: string;
  /** 发送方:main = 主对话,否则是协同 agent 的 id */
  from: string;
  to: string;
  /** task(派单)/ guide(引导)/ answer(回答提问)/ ask(提问)/ report(上报)/ note(兄弟互递) */
  kind: string;
  text: string;
  at: number;
  read: boolean;
}

/** 协同面板:过程日志的一行(面板「过程」页) */
export interface WailsCollabLogLine {
  at: number;
  /** start | think | text | tool | result | usage | msg | err | done | status */
  kind: string;
  text: string;
}

/** 协同面板:累计 token 用量(与主对话 ConversationUsage 同口径) */
export interface WailsCollabUsage {
  promptTokens: number;
  completionTokens: number;
  cacheHitTokens: number;
  reasoningTokens: number;
}

/** 协同面板:一个协同 agent 的快照(独立上下文,与主对话共享工作区与模型) */
export interface WailsCollabAgent {
  id: string;
  name: string;
  /** 派单原话(含主对话给的背景) */
  task: string;
  /** running | idle | done | stopped | error */
  status: string;
  /** 已经跑过的对话轮数 */
  rounds: number;
  /** 最近一条活动(调用哪个工具 / 出错信息) */
  lastLine: string;
  createdAt: number;
  updatedAt: number;
  /** 与主对话的消息往来(按时间) */
  messages: WailsCollabMsg[];
  /** 纯文本历史(续跑用) */
  turns: { role: string; text: string }[];
  /** 过程日志尾部(完整日志靠 collab:progress 的增量事件累积) */
  log: WailsCollabLogLine[];
  /** 累计 token 用量 */
  usage: WailsCollabUsage;
  /** 最近一轮用的模型 */
  model: string;
  /** 累计工具调用次数 */
  toolCalls: number;
  /** 最近一轮的正文(「输出」页) */
  lastReply: string;
  /** 累计运行耗时(ms) */
  elapsedMs: number;
  /** 正在生成的正文尾部(运行中才有) */
  live: string;
  /** 本轮调用过的工具名(按调用顺序,只有最近几个;面板只显示名字,不给详情) */
  recentTools: string[];
  /** >0 = 正在跑(面板据此实时算已用时长) */
  runStartedAt: number;
}

/** 协同面板:「主对话此刻正卡在 agent_wait 上」的等待状态(没有则 null) */
export interface WailsCollabWait {
  /** 目标名字(空 = 任意协同 agent) */
  agents: string[];
  /** any | message | report | done | round | status */
  event: string;
  /** 人类可读:「等待 写手 的上报」 */
  summary: string;
  /** 开始等待的时刻(面板据此算「已等 Ns」) */
  since: number;
}

export interface WailsCollabListResult {
  agents: WailsCollabAgent[];
  /** 主对话正在等待某个协同 agent 的事件(没有则 null) */
  wait?: WailsCollabWait | null;
  /** 该对话全部协同 agent 的累计用量(含已销毁的):状态栏把总 token 与缓存命中率
   *  按「当前对话的总消耗」合并显示,上下文占比不合并 */
  usage?: WailsCollabUsage | null;
  error?: string;
}

/** 任务面板快照(工作区 plan.md;文件不存在时 exists=false,此时不显示面板) */
export interface WailsPlanSnapshot {
  exists: boolean;
  /** plan.md 的绝对路径 */
  path: string;
  goal: string;
  assume: string;
  unverified: string;
  tasks: WailsPlanTask[];
  /** 已完成条数(展示 done/tasks.length) */
  done: number;
  /** 读取失败的原因(空 = 正常) */
  error: string;
}

/** 一份常驻上下文文件的展示快照(顶栏「上下文」面板) */
export interface WailsMemoryFile {
  /** agents = 项目规范(AGENTS.md);project = 工作区记忆(MEMORY.md);global = 全局记忆(global_memory.md) */
  scope: 'agents' | 'project' | 'global';
  /** 显示名 */
  label: string;
  /** 文件绝对路径(空 = 没有可用目录) */
  path: string;
  /** 当前正文 */
  content: string;
  /** 字节上限(0 = 不限;记忆两份每轮全量注入 system prompt) */
  budget: number;
  /** 当前已用字节数 */
  used: number;
  /** 文件是否已存在(首次保存前为 false) */
  exists: boolean;
}

/** 上下文面板一次取齐的三份常驻文件 */
export interface WailsMemorySnapshot {
  /** 当前对话工作区路径(空 = 无工作区) */
  workspacePath: string;
  /** 项目规范 AGENTS.md */
  agents: WailsMemoryFile;
  /** 工作区记忆 MEMORY.md */
  project: WailsMemoryFile;
  /** 全局记忆 global_memory.md */
  global: WailsMemoryFile;
}

/** 上下文构成里的一项(system / 工具 schema / 摘要块 / 一条消息) */
export interface WailsContextInspectItem {
  /** system=常驻提示词;tools=工具 schema 汇总;summary=已压缩摘要;其余为消息角色 */
  kind: 'system' | 'tools' | 'summary' | 'user' | 'assistant' | 'tool' | string;
  /** 补充说明(只写类型徽标说不了的部分,空串 = 无需补充):
   *  工具 schema 项为「schema ×15」、助手调用为「调用 read」、工具结果为工具名 */
  label: string;
  /** 估算 token */
  tokens: number;
  /** 字符数(schema 汇总项为 0) */
  chars: number;
  /** 单行预览 */
  preview: string;
}

/** 清单某一项的全文(点开某一行时按需取) */
export interface WailsContextInspectDetail {
  /** 在 items 里的下标 */
  index: number;
  kind: string;
  label: string;
  tokens: number;
  chars: number;
  text: string;
  /** 篇幅过长被截断(极端大的工具结果) */
  truncated: boolean;
}

/** 一次压缩的记录(上下文面板「最近压缩」:压前压后、方式、耗时) */
export interface WailsCompactRecord {
  /** 完成时刻(RFC3339) */
  at: string;
  /** digest=确定性瘦身(0 模型调用);oneshot=单次摘要;subagent=压缩子 agent */
  mode: 'digest' | 'oneshot' | 'subagent' | string;
  beforeTokens: number;
  afterTokens: number;
  durationMs: number;
  keptUserMsgs: number;
  segments: number;
  summaryRunes: number;
  model: string;
  /** 压缩后占用没下降,已回滚(历史保持不变) */
  inflated: boolean;
}

/** 当前上下文占用概况 + 构成清单(上下文面板「上下文」tab) */
export interface WailsContextInspect {
  model: string;
  /** 上下文窗口 */
  limit: number;
  /** 压缩阈值(%) */
  thresholdPct: number;
  /** 触发线 = limit × 阈值% */
  triggerTokens: number;
  /** 固定开销 = system prompt + 工具 schema */
  fixedTokens: number;
  systemTokens: number;
  schemaTokens: number;
  messageTokens: number;
  totalTokens: number;
  messageCount: number;
  /** 本次可被压缩的条数 */
  compactable: number;
  /** 保底保留(活跃区)条数 */
  retained: number;
  items: WailsContextInspectItem[];
  /** 没有任何消息(新对话) */
  empty: boolean;
}

/** 手动压缩的进度事件(Go 端 runtime.EventsEmit("compact:progress", ...))。
 *  手动压缩没有请求流,进度只能走独立 topic;finished=true 是终态。 */
export interface WailsCompactProgress {
  convId: string;
  /** prepare | round | read | chapter | finish */
  phase: string;
  /** 最近一条进度文案 */
  text: string;
  /** 已读完段数 / 需读段数(0 = 未知) */
  done: number;
  total: number;
  /** 起始时刻(ms):前端据此显示已用秒数 */
  startedAt: number;
  finished: boolean;
  canceled?: boolean;
  error?: string;
  /** 过程日志全量快照(每次模型请求/返回/工具结果一行,面板重开靠它恢复) */
  logs?: { at: number; text: string }[];
  /** 这条事件只更新日志列表(阶段/文案沿用上一份) */
  logAppend?: boolean;
  summary?: string;
  coveredCount?: number;
  removed?: number;
  model?: string;
  durationMs?: number;
}

/** UI 状态存储(localStorage 的后端替代):一次性读取的全部键值 */
export interface WailsUIStateSnapshot {
  values: Record<string, string>;
  error?: string;
}

/** 关闭被拦下的载荷(有进行中的任务时宿主推 app:close-confirm,前端弹确认框) */
export interface WailsCloseConfirmEvent {
  /** 正在生成回复的对话数 */
  streams: number;
  /** 运行中的后台任务数 */
  bgTasks: number;
}

declare global {
  interface Window {
    runtime?: {
      WindowMinimise: () => void;
      WindowToggleMaximise: () => void;
      WindowIsMaximised: () => Promise<boolean>;
      /** 设置窗口标题(任务栏文字随之变化) */
      WindowSetTitle: (title: string) => void;
      Quit: () => void;
      BrowserOpenURL: (url: string) => void;
      /** 监听文件拖放结束(宿主接管拖放后才有效):坐标 + 真实路径列表 */
      OnFileDrop?: (cb: (x: number, y: number, paths: string[]) => void, useDropTarget?: boolean) => void;
      /** 移除文件拖放监听 */
      OnFileDropOff?: () => void;
      EventsOn: {
        (topic: 'chat:stream', callback: (data: WailsStreamEvent) => void): () => void;
        (topic: 'app:close-confirm', callback: (data: WailsCloseConfirmEvent) => void): () => void;
        (topic: 'compact:progress', callback: (data: WailsCompactProgress) => void): () => void;
        (topic: string, callback: (data: any) => void): () => void;
      };
      EventsOff: (topic: string, ...more: string[]) => void;
    };
    go?: {
      main: {
        App: {
          StartStream: (req: WailsStreamRequest) => void;
          StopStream: (requestId: string) => void;
          /** 引导注入:把一条纠错消息投递给该对话正在进行的回复(不打断本轮,
           *  引擎在模型下一次请求前作为 user 消息追加);附件与普通发送同构,只把
           *  本地路径清单拼进引导文本。返回实际注入全文，空串表示未投递。 */
          InjectGuidance: (
            convId: string,
            requestId: string,
            guideId: string,
            text: string,
            images: { path: string; name: string }[],
            files: { path: string; name: string; isDir?: boolean }[]
          ) => Promise<string>;
          /** 关闭保护:有进行中的任务时宿主拦下关闭,用户确认「仍然关闭」后调用本方法放行 */
          ConfirmQuit: () => void;
          GenerateMeta: (text: string) => Promise<WailsMetaResult>;
          GetConfig: () => Promise<Settings>;
          SaveConfig: (cfg: Settings) => Promise<void>;
          UpdateMobileWeb: (enabled: boolean) => Promise<MobileWebStatus>;
          /** 手机局域网访问当前状态:候选链接(首选在前)与防火墙提示;服务未开启时 urls 为空 */
          GetMobileWebStatus: () => Promise<MobileWebStatus>;
          /** 再次尝试放行防火墙(不换口令),返回最新状态 */
          RetryMobileWebFirewall: () => Promise<MobileWebStatus>;
          FetchModels: (req: WailsModelListRequest) => Promise<WailsModelListResult>;
          /** 弹出文件选择框(图片与视频/图片/视频/所有文件),结果按拖放同一套规则分流 */
          PickAttachments: (convId: string) => Promise<DroppedPaths>;
          /** 弹出目录选择框,返回所选目录绝对路径(取消返回空串) */
          PickFolder: () => Promise<string>;
          /** 历史消息附图缩略图 URL(长边 ≤320px;失败返回空串,前端显示文件名占位) */
          ImageThumbURL: (path: string) => Promise<string>;
          /** 分流一次拖放的路径(图片转附件、其它文件与文件夹转路径) */
          HandleDroppedPaths: (convId: string, paths: string[]) => Promise<DroppedPaths>;
          /** 读剪贴板里的文件/文件夹(CF_HDROP)与图片对象(CF_DIB/PNG)并按同一规则分流;
           *  两个 has* 都为 false 表示剪贴板里没有可落盘的附件,调用方应走文本/截图粘贴 */
          PasteClipboardAttachments: (convId: string) => Promise<ClipboardAttachments>;
          /** 把剪贴板图片(data URI)落盘为对话附件,返回附件信息 */
          SavePastedImage: (convId: string, dataUri: string, name: string) => Promise<PickedImage>;
          /** 把粘贴的大段纯文本落盘为对话工作区文件,返回附件信息(消息里只带路径,见 paste_text.go) */
          SavePastedText: (convId: string, text: string) => Promise<PickedFile>;
          /* 工作区 */
          CreateWorkspace: (convId: string) => Promise<string>;
          /* 工具显示名与附图上限(前端兜底表的单一来源) */
          ToolLabelSets: () => Promise<{
            builtin: Record<string, string>;
            mcpServers: Record<string, string>;
            mcpTools: Record<string, Record<string, string>>;
            /** 命令执行工具的名字 = 本机 shell 名(pwsh/powershell/cmd/sh) */
            shell: string;
          }>;
          /** 单条消息可附带的图片张数上限(与 view_image 共用 agent.MaxAttachedImages) */
          AttachImageLimit: () => Promise<number>;
          /** 启动提示(当前:旧格式提示词文件已停用并备份);无提示返回空串 */
          ConsumeStartupNotice: () => Promise<string>;
          /** 临时工作区根目录(%AppData%\Felix\workspace),用于区分临时工作区与用户打开的文件夹 */
          WorkspaceRootDir: () => Promise<string>;
          /** 已登记的「对话 id → 工作区路径」快照(只读,不懒创建);
           *  启动时以它为准回填 UI 索引里丢失/过期的 workspace */
          RegisteredWorkspaces: () => Promise<Record<string, string>>;
          /** 当前对话工作区里的文件与文件夹(输入框 `@` 引用补全用,前端本地过滤) */
          ListWorkspaceFiles: (convId: string) => Promise<import('./types').WorkspaceFileList>;
          DeleteWorkspace: (convId: string) => Promise<void>;
          /** 对话被「历史保留条数」自动裁剪出历史时调用:回收进程侧资源(停协同 agent、终止它名下的后台任务),不删磁盘数据 */
          ForgetConvRuntime: (convId: string) => Promise<void>;
          /** 删除对话前探测工作区影响(是否内置工作区/共享/文件数),用于提示用户 */
          InspectWorkspaceForDelete: (convId: string) => Promise<WailsWorkspaceDeleteImpact>;
          /** 复用 fromConvId 的工作区给 toConvId(新对话共享同一工作区) */
          ReuseWorkspace: (toConvId: string, fromConvId: string) => Promise<string>;
  /** 把已有工作区路径登记给新对话(历史栏空分组下新建对话用;目录不存在时重建) */
  ReuseWorkspacePath: (toConvId: string, path: string) => Promise<string>;
          /** 把临时对话转为永久对话:destParent 为空=原地重命名(搬进 %AppData%\Felix\projects),
           *  非空=移动并重命名(搬到 <destParent>\<name>);返回新工作区路径 */
          PromoteWorkspace: (convId: string, name: string, destParent: string) => Promise<WailsWorkspacePromoteResult>;
          OpenWorkspaceFolder: () => Promise<WailsWorkspaceOpenResult>;
          SelectDirectory: () => Promise<string>;
          /** 在系统资源管理器中打开对话工作区 */
          OpenWorkspaceInExplorer: (convId: string) => Promise<string>;
          /** 列出本机可用的打开工作区方式(资源管理器 + 探测到的 IDE) */
          ListWorkspaceOpeners: () => Promise<WailsWorkspaceOpener[]>;
          /** 用指定方式打开对话工作区(openerId 来自 ListWorkspaceOpeners) */
          OpenWorkspaceWith: (convId: string, openerId: string) => Promise<WailsWorkspaceOpenResult>;
          /** 在系统资源管理器中打开指定目录(技能目录路径点击等) */
          OpenDirInExplorer: (path: string) => Promise<boolean>;
          /** 气泡路径点击:探测路径类型 */
          InspectPath: (path: string) => Promise<PathInspect>;
          /** 批量探测路径是否存在(交付附件卡片给已删除的文件打删除线;只 stat 不读内容) */
          ResolveMessagePaths: (id: string, paths: string[]) => Promise<Record<string, string>>;
          WorkspaceDirsExist: (paths: string[]) => Promise<boolean[]>;
          PathsExist: (paths: string[]) => Promise<boolean[]>;
          /** 用系统默认程序打开文件/目录(前端确认后调用) */
          OpenExternal: (path: string) => Promise<string>;
          /** 读取文本文件内容供自带预览层展示 */
          ReadTextPreview: (path: string) => Promise<TextPreview>;
          /** 工具读过的文件(read/view_image):按对话工作区解析路径并回可预览形态
           *  (文本内容 / 图片 URL / other + 绝对路径) */
          PreviewConversationFile: (convId: string, path: string) => Promise<import('./types').ToolFilePreview>;
          /** 正文里的本地图片路径 → 可显示的本地图片 URL(读不到/不是图片返回空串) */
          ConversationImageURL: (convId: string, path: string) => Promise<string>;
          /** 同上,另带出图后的像素尺寸(用于加载前预留版面,避免消息高度跳动) */
          ConversationImageView: (
            convId: string,
            path: string
          ) => Promise<{ url: string; width: number; height: number }>;
          /** 查看大图:长边 ≤1200 的本地图片 URL(读不到/非图片/超限返回空串) */
          ImagePreviewURL: (path: string) => Promise<string>;
          /** 在资源管理器中打开文件所在目录并选中它(交付卡片的工作区外文件) */
          RevealInExplorer: (path: string) => Promise<string>;
          /** 保存附件到用户选择的位置,返回保存路径(取消返回空) */
          SaveAttachment: (convId: string, srcPath: string) => Promise<string>;
          /** 把一批展示附件整体另存为一个文件夹(弹出目录选择) */
          SaveBatchFolder: (
            convId: string,
            group: string,
            paths: string[]
          ) => Promise<{ path: string; error: string }>;
          /** 返回附件 HTML 的本地预览 URL(相对资源可加载) */
          ReadInlineHtml: (convId: string, srcPath: string) => Promise<{ content: string; error: string }>;
          /** 读取附件内容(HTML 预览),返回 { content, error } */
          ReadAttachment: (convId: string, srcPath: string) => Promise<{ content: string; error: string }>;
          /* agent / 权限 */
          AnswerToolAsk: (callId: string, allow: boolean) => Promise<void>;
          /** 提交 ask_user 表单回答(answers 为可读化回答文本) */
          AnswerForm: (callId: string, answers: string) => Promise<void>;
    AnswerLoop: (requestId: string, continueLoop: boolean) => Promise<void>;
    /** 记录该对话当前使用的模型(切换模型后,正在跑的工具循环下一轮即改用新模型) */
    SetConversationPermission: (convId: string, mode: string) => Promise<void>;
    SetConversationModel: (convId: string, model: string) => Promise<void>;
    /** 记录该对话当前的思考强度(协同 agent「跟随主对话思考强度」时由后端读取) */
    SetConversationThinking: (convId: string, level: string) => Promise<void>;
          /* 常驻上下文查看/编辑(顶栏「上下文」面板) */
          /** 读取当前对话的项目规范 AGENTS.md、工作区记忆与全局记忆 */
          GetMemories: (convId: string) => Promise<WailsMemorySnapshot>;
          /** 手动压缩上下文:交给压缩子 agent 整理旧回合,返回摘要与覆盖条数 */
          CompressContext: (req: {
            convId: string;
            history: WailsChatMessage[];
            compactedSummary: string;
            compactedCount: number;
            model: string;
            maxContextTokens: number;
            quality: 'quality' | 'max';
          }) => Promise<{
            summary: string;
            coveredCount: number;
            removed: number;
            model: string;
            durationMs: number;
          }>;
          /** 取消该对话正在运行的手动压缩(没有运行中的压缩返回 false) */
          CancelCompact: (convId: string) => Promise<boolean>;
          /** 该对话当前的手动压缩状态(面板打开时同步一次);无运行中的压缩返回零值 */
          CompactStatus: (convId: string) => Promise<WailsCompactProgress>;
          /** 该对话最近的压缩记录(新的在前):压前压后、方式、耗时 */
          CompactHistory: (convId: string) => Promise<WailsCompactRecord[]>;
          /** 查看当前上下文:固定开销 + 逐条消息的估算占用与预览(只读) */
          InspectContext: (req: {
            convId: string;
            history: WailsChatMessage[];
            compactedSummary: string;
            compactedCount: number;
            model: string;
            maxContextTokens: number;
          }) => Promise<WailsContextInspect>;
          /** 取上下文清单某一项的全文(点开详情用;下标与 items 一一对应) */
          InspectContextDetail: (
            req: {
              convId: string;
              history: WailsChatMessage[];
              compactedSummary: string;
              compactedCount: number;
              model: string;
              maxContextTokens: number;
            },
            index: number,
          ) => Promise<WailsContextInspectDetail>;
          /** 整体覆盖一份文件(空内容 = 清空;记忆超体积上限或非法 scope 会 reject) */
          SaveMemory: (
            convId: string,
            scope: 'agents' | 'project' | 'global',
            content: string,
          ) => Promise<WailsMemoryFile>;
          /* 后台任务(命令工具 background:true 启动的长驻进程) */
          /** 列出该对话的后台任务(运行中在前;无任务返回空数组) */
          ListBackgroundTasks: (convId: string) => Promise<WailsBgTask[]>;
          /** 手动结束一个后台任务(面板「结束」按钮);约 3 秒未退出则 reject */
          KillBackgroundTask: (convId: string, taskId: string) => Promise<string>;
          /* 任务面板(工作区 plan.md) */
          /** 读该对话工作区的 plan.md 并解析成任务快照(文件不存在时 exists=false) */
          ReadPlanTasks: (convId: string) => Promise<WailsPlanSnapshot>;
          /* 协同 agent(多对话互联) */
          /** 该对话派出的协同 agent 快照(含状态、最近活动、消息往来) */
          CollabList: (convId: string) => Promise<WailsCollabListResult>;
          /** 以用户身份给协同 agent 发消息(它没在跑时会唤醒);空串=成功,否则是提示文本 */
          CollabSendUser: (convId: string, agent: string, text: string) => Promise<string>;
          /** 销毁一个协同 agent(取消正在跑的循环);空串=成功 */
          CollabStopAgent: (convId: string, agent: string) => Promise<string>;
          /** 销毁该对话的全部协同 agent(删除对话时调用);返回销毁数量 */
          CollabStopAll: (convId: string, reason: string) => Promise<number>;
          /** 让它从上次中断处继续(保留上下文与已完成的产出);空串=成功 */
          CollabRetryAgent: (convId: string, agent: string) => Promise<string>;
          /* OCR 工具:默认关闭,启用后按需下载推理引擎与模型 */
          OCRStatus: () => Promise<import('./types').OCRStatus>;
          OCRDownload: () => Promise<void>;
          /* MCP */
          RefreshMCP: () => Promise<WailsMCPStatus[]>;
          MCPStatusList: () => Promise<WailsMCPStatus[]>;
          /* Skill */
          ListSkills: () => Promise<Skill[]>;
    DefaultSkillDir: () => Promise<string>;
          /* 提示词片段 */
          /** 列出全部可编辑片段(系统提示词 + 内置工具描述) */
          ListPrompts: () => Promise<PromptInfo[]>;
          /** 保存用户覆盖(空内容/坏模板会 reject) */
          SavePrompt: (key: string, text: string) => Promise<void>;
          /** 删除覆盖,恢复出厂默认 */
          ResetPrompt: (key: string) => Promise<void>;
          /** 用样例变量渲染预览 */
          PreviewPrompt: (key: string, text: string) => Promise<string>;
          /** 创建自定义提示词文件并返回所在目录，已有文件不覆盖 */
          CreateCustomPrompts: () => Promise<string>;
          /** 把全部生效片段导出成一份完整文件(整份编辑用),返回文件路径 */
          ExportPrompts: () => Promise<string>;
          /** 提示词文件所在目录 %AppData%\Felix\prompts */
          PromptDir: () => Promise<string>;
          /** 系统已安装字体列表(内容字体下拉;非 Windows 返回空) */
          ListSystemFonts: () => Promise<string[]>;
          /** 按模型返回思考模式能力(思考下拉的自适应来源:可选档位 + 说明) */
          ThinkingCaps: (model: string) => Promise<ThinkingCaps>;
          /* 版本管理 */
          CommitWorkspace: (convId: string, title: string, summary: string, messages: unknown) => Promise<WailsCommitResult>;
          /** 对话持久化:消息正文落盘(%AppData%\Felix\conversations\,不 git 提交) */
          SaveConversation: (convId: string, title: string, summary: string, savedAt: string, messages: unknown) => Promise<WailsCommitResult>;
          /** 对话持久化:按需读回消息正文 */
          LoadConversation: (convId: string) => Promise<WailsConvSnapshot>;
          /** 只回退工作区代码到指定版本(气泡「回退到此回复」用,不动对话快照) */
          RevertWorkspaceCode: (convId: string, hash: string) => Promise<WailsRevertCodeResult>;
          /* UI 状态存储(localStorage 的后端替代,%AppData%\Felix\uistate\) */
          /** 一次性读出全部键值(启动预热内存镜像) */
          UIStateLoad: () => Promise<WailsUIStateSnapshot>;
          /** 写入一个键值;返回空串表示成功,否则为错误信息 */
          UIStateSave: (key: string, value: string) => Promise<string>;
          /** 删除一个键;返回空串表示成功 */
          UIStateDelete: (key: string) => Promise<string>;
          /* 性能埋点(卡顿诊断,详见 utils/perfProbe.ts) */
          /** 上报前端性能事件(JSON 对象或数组);返回空串表示成功 */
          PerfReport: (payload: string) => Promise<string>;
          /** 转储当前进程现场(goroutine 分布 + 堆统计),返回一行摘要 */
          PerfDump: () => Promise<string>;
          /** 性能日志目录(%AppData%\Felix\logs) */
          PerfLogDir: () => Promise<string>;
        };
      };
    };
  }
}

export {};
