import type { SoundStyle } from './utils/notification';
import type { ModelContexts } from './utils/context';

/** 过程状态行的当前动作:等待首个响应 / 思考中 / 工具执行中 / 正文输出中 / 已完成
 * (气泡内唯一的执行态指示;过程细节另见过程弹层) */
export type ProcessState = 'waiting' | 'thinking' | 'tools' | 'output' | 'done';

/** 过程弹层里的步骤渲染项(MessageItem 的 buildStepList 产出:组件 + props) */
export interface ProcessStep {
  key: string;
  comp: unknown;
  props: Record<string, unknown>;
}

/** 思考强度档位:off 关闭 / low 低 / medium 中 / high 高 / xhigh 超高 / max 最高(与 Go 端 ThinkingParamFor 档位一致) */
export type ThinkingLevel = 'off' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';

/** 思考强度档位选项(顺序即展示顺序;label 供提示使用,short 是按钮组上的极短标签。
 *  注意:各模型实际可选项由后端 ThinkingCaps 按模型给出,这里只是兜底全档) */
export const THINKING_LEVELS: ReadonlyArray<{ value: ThinkingLevel; label: string; short: string }> = [
  { value: 'off', label: '关闭思考', short: '关' },
  { value: 'low', label: '低强度', short: '低' },
  { value: 'medium', label: '中强度', short: '中' },
  { value: 'high', label: '高强度', short: '高' },
  { value: 'xhigh', label: '超高强度', short: '超高' },
  { value: 'max', label: '最高强度', short: '最高' },
];

/** 思考强度归一化(全应用唯一口径,值清单取自 THINKING_LEVELS):
 *  兼容旧数据 boolean(true→medium, false→off);非法值 → undefined(调用方决定跟随默认还是强制 medium)。 */
export function normalizeThinking(v: unknown): ThinkingLevel | undefined {
  if (v === true) return 'medium';
  if (v === false) return 'off';
  const hit = THINKING_LEVELS.find((o) => o.value === v);
  return hit ? hit.value : undefined;
}

/** 思考档位选项(后端按模型给出:标签随模型能力变化,desc 说明该档实际下发什么) */
export interface ThinkingOption {
  value: ThinkingLevel;
  label: string;
  /** 按钮组上的极短标签(1~2 字;缺省时前端退化取 label) */
  short?: string;
  desc?: string;
}

/** 模型思考模式能力(前端思考下拉据此自适应)
 *  - level:可关闭 + 强度档;off 档标签可能是「跟随默认」(该模型关不掉思考)
 *  - switch:只有开/关,强度档折叠成「开启思考」一项
 *  - always:思考始终开启,只能调强度(没有 off 档)
 *  - none:未收录该模型的思考参数,选择不生效(由服务端默认) */
export interface ThinkingCaps {
  model: string;
  mode: 'level' | 'switch' | 'always' | 'none';
  options: ThinkingOption[];
  /** 一句话说明(下拉框 title 提示:为什么不可关闭/选了会怎样) */
  note: string;
}

/** 消息内容块(渲染块:p/ul/quote/code/h1-h4/hr/table) */
export type Block = (  | { type: 'p'; text: string }
  | { type: 'h1'; text: string }
  | { type: 'h2'; text: string }
  | { type: 'h3'; text: string }
  | { type: 'h4'; text: string }
  | { type: 'hr' }
  | { type: 'ul'; items: string[] }
  | { type: 'quote'; text: string }
  | { type: 'code'; lang?: string; text: string }
  | { type: 'table'; headers: string[]; rows: string[][] }
) &
  // 该块在源文本(含工具锚点占位符)中的起始字符偏移,用于把展示附件定位到正文对应位置
  { start?: number };

/** 模型回复用量指标(流式结束后由 Go 端从 usage 与计时计算) */
export interface ReplyStats {
  promptTokens: number; // 输入 token
  completionTokens: number; // 输出 token
  cacheHitTokens: number; // 缓存命中 token
  cacheMissTokens: number; // 缓存未命中 token
  thinkingTokens: number; // 思考过程 token(部分 API 提供,拿不到为 0)
  firstMs: number; // 请求开始 → 首次响应(ms)
  totalMs: number; // 请求开始 → 结束(ms)
}

/** 对话级累计用量(每次请求结束累加,状态栏显示) */
export interface ConversationUsage {
  /** 累计输入 token(含缓存命中与未命中) */
  inputTokens: number;
  /** 最近一次请求的输入 token(上下文占比用,反映当前窗口实际占用) */
  lastInputTokens: number;
  /** 累计缓存命中输入 token */
  cacheHitTokens: number;
  /** 累计输出 token(正文 + 思考) */
  outputTokens: number;
  /** 累计思考过程 token(部分 API 提供,拿不到为 0) */
  thinkingTokens: number;
}

/** 协同 agent 的累计用量(该对话全部协同 agent,含已销毁的;Go 端 CollabList 下发)。
 *  状态栏把「总 token / 缓存命中」按「当前对话的总消耗」合并统计它,上下文占比不合并。 */
export interface CollabUsage {
  promptTokens: number;
  completionTokens: number;
  cacheHitTokens: number;
  reasoningTokens: number;
}

/** 消息段(数据驱动气泡模型:一条 AI 回复 = 有序的段序列)。
 * think 段:思考过程(每轮独立);text 段:正文(markdown);tool 段:工具调用状态。
 * open = 段仍在流式接收中(渲染时显示光标);tool 段位置即段序,不依赖文本锚点。 */
export type Seg =
  | {
      type: 'think';
      id: string;
      text: string;
      open: boolean;
      round?: number;
    }
  | {
      type: 'text';
      id: string;
      text: string;
      open: boolean;
      round?: number;
    }
  | {
      type: 'tool';
      /** 段 id:通常是后端 callId;续写(「继续」)时带 r<偏移>- 命名空间前缀 */
      id: string;
      /** 后端原始 callId(段 id 带命名空间前缀时保留原文) */
      callId?: string;
      tool: string;
      label?: string;
      loopReport?: string;
      args?: string;
      /** 流式预览，不代表已收到完整参数或已开始执行。 */
      previewPath?: string;
      status: 'running' | 'done' | 'error' | 'denied' | 'interrupted';
      result?: string;
      /** 压缩卡片的实时进度(仅 tool === 'compact_context') */
      progress?: { phase: string; text: string; done: number; total: number };
      /** 虚拟工具段:不是模型发起的工具调用(如「压缩上下文」过程卡片)。
       *  只用于界面展示,回传模型时一律跳过(见 useConversations.resumeHistory)。 */
      virtual?: boolean;
      /** 完整输出的落盘路径(结果超长时后端写进正文的「[结果已保存] 路径」行) */
      resultPath?: string;
      /** 工具结果原始字符数(大于 result 长度说明气泡里已被截断) */
      resultChars?: number;
      error?: string;
      attachments?: Attachment[];
      durMs?: number;
      time?: string;
      ts?: number;
      round?: number;
    };

/** 一次压缩运行的实时状态。
 *  两路来源汇到同一份:自动压缩(引擎在工具循环里发起,气泡里有对应的虚拟工具卡片)
 *  与手动压缩(上下文面板按钮)。存于 App 层——面板一关就卸载,压缩却还在跑。 */
/** 压缩过程日志的一行(与后端 CompactLogLine 同构) */
export interface CompactLogLine {
  /** 毫秒时间戳 */
  at: number;
  text: string;
}

export interface CompactRunState {
  convId: string;
  source: 'auto' | 'manual';
  /** 手动压缩选用的档位(quality=保留质量 / max=极致压缩;自动压缩为空)。
   *  面板据此让**被点的那颗**压缩按钮变成「压缩中…」+ 转动圈 */
  quality?: 'quality' | 'max';
  /** prepare | round | read | chapter | finish */
  phase: string;
  /** 最近一条进度文案(给人看的) */
  text: string;
  /** 已读完段数 / 需读段数(0 = 未知) */
  done: number;
  total: number;
  /** 起始时刻(ms):状态栏据此显示已用秒数 */
  startedAt: number;
  /** 已结束(成功/失败/取消) */
  finished: boolean;
  /** 过程日志(每次模型请求/返回/工具结果一行,自动滚屏) */
  logs: CompactLogLine[];
  canceled: boolean;
  error: string;
  /** 终态结论文案 */
  result: string;
  summary: string;
  coveredCount: number;
  removed: number;
  durationMs: number;
}

/** 本轮回复的非正常结束信息(调用出错异常中断 / 用户主动停止)。
 *  由 App 层在流式收尾时写入,气泡下方渲染一条提示条,支持查看详情与继续。 */
export interface InterruptInfo {
  /** error = 调用出错等异常中断;stopped = 用户主动停止 */
  kind: 'error' | 'stopped';
  /** 一句话摘要(提示条标题行) */
  message: string;
  /** 完整详情(错误原文、模型、请求 id、时间等),「查看详情」展开时显示 */
  detail?: string;
  /** 中断发生时刻(ms 时间戳) */
  at?: number;
}

export interface ChatMessage {
  id: string;
  role: 'user' | 'ai';
  time: string;
  /** AI 思考过程(本地模拟时代遗留,现基本不使用) */
  think?: string;
  /** 富文本块数据(轻量 markdown 渲染产物;与 text 字段二选一) */
  blocks?: Block[];
  /** 消息段模型(数据驱动:AI 回复的有序段序列;取代 text/think/steps 三字段) */
  segments?: Seg[];
  /** 播放视图(仅流式/播放期间存在):打字机截断后的段序列,渲染优先;数据仍存 segments */
  view?: Seg[];
  /** 用户消息纯文本 / AI 流式累积全文(旧数据兼容) */
  text?: string;
  /** 用户消息附带的图片(只存路径与文件名;缩略图渲染时经 App.ImageThumbURL 懒加载为 URL,
   *  不把 base64 写进对话数据,否则 uistate 会膨胀到几十 MB) */
  images?: MessageImage[];
  /** 用户消息附带的文件与文件夹(只存路径/名称/是否目录;气泡里渲染成文件卡片) */
  files?: MessageFile[];
  /** 正在流式回复中 */
  streaming?: boolean;
  /** 本次回复请求的开始时刻(ms 时间戳):气泡右下角实时耗时的锚点。
   * 锚在数据层而不是组件挂载时刻——虚拟滚动会卸载/重挂消息,
   * 挂载时刻计时会导致耗时忽长忽短(看着像"只算了最近一个工具的时间")。 */
  startedAt?: number;
  /** 已定格的执行耗时(ms):同一气泡被「继续」多次时逐段累加。
   *  中断(用户停止/报错/关窗)与完成时写入并清掉 startedAt;
   *  「继续」时保留它、只重置 startedAt,右下角耗时便在此基础上继续累加。 */
  elapsedMs?: number;
  /** 该回复完成时的内置版本库 HEAD hash:供气泡「回退到此回复」把代码回退到
   *  这条回复产生时的状态(旧数据没有该字段,回退时只截断对话) */
  headCommit?: string;
  /** 播放立即完成(用户停止/异常结束):剩余内容瞬间全显,不再逐字播放 */
  playFast?: boolean;
  /** 思考内容已全部渲染完成(正文开始播放时置位,用于思考块提前折叠) */
  thinkDone?: boolean;
  /** 旧数据兼容:false = 该消息不进入后续请求(手动上下文管理已移除,不再产生该字段) */
  inContext?: boolean;
  /** 非正常结束信息(异常中断 / 用户停止;正常完成的回复没有该字段) */
  interrupt?: InterruptInfo;
  /** 用户消息是「引导」:本轮回复进行中投递的纠错消息(旧数据形态)。
   *  新数据不再留独立用户气泡:引导挂在 AI 回复气泡内(见 guides),这里仅兼容旧对话。 */
  guide?: boolean;
  /** AI 回复进行中投递的引导(不打断本轮):渲染在该条 AI 气泡内的一行提示,
   *  与独立用户气泡区分,溢出截断、点击展开全文。 */
  guides?: GuideNote[];
  /** 模型用量指标(仅 AI 消息) */
  stats?: ReplyStats;
  /** agent 工具调用过程(仅 agent 模式 AI 消息) */
  steps?: AgentStep[];
}

/** 一条「引导」记录(回复进行中投递的纠错消息,不打断本轮,见 useSendQueue.guideQueued) */
export interface GuideNote {
  /** 引导正文(用户原话) */
  text: string;
  /** 本次投递 id，区分正文相同的多条引导 */
  id?: string;
  /** 实际注入给模型的完整文本(引导带附件时 = 原话 + 路径清单)，供 Loop 恢复。 */
  key?: string;
  /** 这条引导带了多少个附件(图片/视频/文件);0 或缺省表示纯文本引导 */
  attachCount?: number;
  /** 历史引导只有数量，新记录保留可供预览的路径，不存图片内容。 */
  images?: MessageImage[];
  files?: MessageFile[];
  /** 投递时刻(HH:MM) */
  time: string;
  /** 投递时刻时间戳(ms;旧数据可能缺失) */
  ts?: number;
}

/** agent 工具调用步骤(渲染在 AI 气泡上方的时间线) */
export interface AgentStep {
  id: string; // 工具调用 id(callId)
  tool: string; // 工具名(编码名)
  label?: string; // 可读原名(MCP 工具为 server / tool)
  args?: string; // 参数 JSON
  result?: string; // 结果(截断)
  error?: string; // 错误信息
  status: 'running' | 'done' | 'error' | 'denied';
  time: string; // 工具调用起始时间(HH:MM)
  /** 工具调用起始时间戳(ms,用于计算用时;旧数据可能缺失) */
  ts?: number;
  /** 工具调用用时(ms,终态时计算;旧数据可能缺失) */
  durMs?: number;
  /** 工具调用时已输出的正文字符数(内联锚点:工具条跟随在调用时刻的正文末尾;旧数据缺省时兜底显示在正文尾部) */
  offset?: number;
  /** 展示类工具(show_files)产生的附件 */
  attachments?: Attachment[];
}

/** 展示附件(show_files 工具,渲染在工具调用处的正文流中,可另存) */
export interface Attachment {
  path: string;
  name: string;
  size: number;
  /** 分组名(可选,同一批文件共享) */
  group?: string;
  /** 介绍(可选,同一批文件共享) */
  intro?: string;
  /** 文件在本轮对话工作区之外(如用户自己的现有文件):操作改为「打开所在位置」 */
  external?: boolean;
}

/** 附件批次(一次 show_files 调用的一组文件,共享 group/intro,按锚点插入正文) */
export interface AttachmentBatch {
  group: string;
  intro: string;
  files: Attachment[];
}

/** 气泡路径点击:路径探测结果(前端据此选择打开方式) */
export interface PathInspect {
  exists: boolean;
  isDir: boolean;
  isExecutable: boolean;
  isText: boolean;
  size: number;
  error: string;
}


/** 气泡文本文件预览结果(自带预览弹出层) */
export interface TextPreview {
  content: string;
  truncated: boolean;
  error: string;
}

/** 工具读过的文件 → 前端可预览形态(kind: text / image / other;见 file_preview.go) */
export interface ToolFilePreview {
  kind: 'text' | 'image' | 'other' | '';
  /** 解析后的绝对路径(相对路径按对话工作区解析) */
  path: string;
  title: string;
  content: string;
  truncated: boolean;
  /** kind=image:可直接放进 <img src> 的本地图片 URL(见 localimage.go;不再是 data URI) */
  url: string;
  error: string;
}

/** 输入区附件(Go PickAttachments / 拖放 / 粘贴返回)。
 *  只带 path:预览缩略图由 App.ImageThumbURL 按路径取 URL,不再整份 base64 过 IPC。 */
export interface PickedImage {
  path: string;
  name: string;
  /** 已不再使用(保留字段兼容后端绑定) */
  dataUri: string;
  error: string;
}

/** 已发送消息里留存的图片引用(气泡展示用;真实文件在本地路径上) */
export interface MessageImage {
  path: string;
  name: string;
}

/** 已发送消息里留存的文件/文件夹引用(气泡展示用) */
export interface MessageFile {
  path: string;
  name: string;
  isDir: boolean;
}

/** 一次拖放 / 一次附件选择 / 一次剪贴板粘贴的分流结果(Go classifyPaths):
 *  图片进媒体附件,其它文件与文件夹进结构化 files */
export interface DroppedPaths {
  images: PickedImage[];
  /** 文件与文件夹附件(只带路径与名称,发送时由宿主前置进用户请求) */
  files: PickedFile[];
  /** 与 files 同源的裸路径(兼容旧调用方) */
  paths: string[];
  errors: string[];
}

/** 一次剪贴板粘贴的结果:hasFiles / hasImages 都为 false 表示剪贴板里没有可落盘的
 *  文件或图片对象,前端应回退到原有逻辑(纯文本照常粘贴、WebView 层截图按位图落盘) */
export interface ClipboardAttachments extends DroppedPaths {
  /** 剪贴板里有文件/文件夹(CF_HDROP) */
  hasFiles: boolean;
  /** 剪贴板里是图片对象(CF_DIB / PNG,只有像素没有路径),已落盘为附件 */
  hasImages: boolean;
}

/** 一个文件或文件夹附件(路径 + 名称 + 是否目录) */
export interface PickedFile {
  path: string;
  name: string;
  isDir: boolean;
}

/** 输入区候选浮层的一项(`/` 指令与 `@` 文件引用共用) */
export interface HintItem {
  /** 唯一键(渲染用) */
  key: string;
  /** 主文案(指令标题 / 文件相对路径) */
  label: string;
  /** 次要说明(指令才有:命令名与一句话描述) */
  desc?: string;
  /** 左侧符号:指令是 /,文件引用是 @ */
  mark: string;
  /** 目录条目(符号换成警示色,与附件托盘里文件夹图标的配色一致) */
  isDir?: boolean;
}

/** 工作区里的一个条目(`@` 引用补全用;rel 相对工作区根,目录以 / 结尾) */export interface WorkspaceFileEntry {
  rel: string;
  isDir: boolean;
}

/** 当前对话工作区的文件清单(Go ListWorkspaceFiles)。
 *  拿一次在前端本地过滤(@ 每敲一个字符不必再问后端) */
export interface WorkspaceFileList {
  /** 工作区绝对路径(选中的相对路径据此拼成绝对路径) */
  root: string;
  entries: WorkspaceFileEntry[];
  /** 条目数触顶(大工作区只送了前若干条) */
  truncated: boolean;
  /** 取不到工作区时的说明(空串表示正常) */
  error: string;
}

/** 附件按钮菜单项:files=图片/任意文件(同一个文件对话框),folder=选文件夹 */
export type AttachMode = 'files' | 'folder';

/** 剪贴板里的图片(前端读成 data URI,交给 Go SavePastedImage 落盘换真实路径) */
export interface PastedImage {
  dataUri: string;
  name: string;
}

/** 排队待发送的消息:AI 正在回复时用户再次发送,不打断本轮,先入队,
 *  本轮全部结束后自动发出;排队项可「引导」(不打断本轮,投递给模型下一次请求)、
 *  「发送」(空闲时直接发出)、改写正文或移除。
 *  持久化在 uistate(`wrc-send-queue`,附件只留路径不存 base64):
 *  关闭应用后未发出的消息仍在,重启后照队列继续发。 */
export interface QueuedSend {
  id: string;
  /** 未送达的引导只能由用户手动重投，不能自动转成普通消息 */
  manual?: boolean;
  /** 消息正文(已去首尾空白) */
  text: string;
  /** 入队时输入区的附件快照(出队发送时一并带上) */
  images: PickedImage[];
  /** 入队时输入区的文件/文件夹附件快照 */
  files: PickedFile[];
}

/** 右键菜单项(对话区域通用:输入区剪切/复制/粘贴、气泡操作)
 *  onSelect 在菜单关闭后调用,弹窗类操作不会被菜单遮挡 */
export interface ContextMenuItem {
  /** 唯一标识(同一次菜单内不重复) */
  key: string;
  /** 显示文字 */
  label: string;
  /** 危险项(删除等):悬停/文字用错误色 */
  danger?: boolean;
  /** 不可用(如无选区时的剪切/复制):置灰且不响应点击 */
  disabled?: boolean;
  /** 选中后执行(菜单已关闭) */
  onSelect: () => void;
}

/** MCP server 接入配置(设置界面管理) */
export interface MCPServer {
  name: string;
  type: 'stdio' | 'http' | 'sse';
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  enabled: boolean;
}

/** MCP 连接状态(Go 端返回) */
export interface MCPStatus {
  name: string;
  type: string;
  enabled: boolean;
  status: 'disabled' | 'connected' | 'error';
  error: string;
  toolCount: number;
  tools: { name: string; rawName: string; description: string; readOnly: boolean }[];
}

/** 技能(skill 扫描结果) */
export interface Skill {
  name: string;
  description: string;
  path: string;
  dir: string;
  parent?: string; // 父技能目录名(仅子技能有)
  source?: string; // "default" | "user" | "workspace"
}

/** 可编辑提示词片段(设置 → 提示词;对应 Go 端 PromptInfo) */
export interface PromptInfo {
  key: string; // 片段名(也是覆盖文件名)
  title: string; // 显示名
  desc: string; // 用途说明
  vars: string[]; // 模板可用变量说明
  kind: 'prompt' | 'tool'; // 系统提示词片段 / 内置工具描述
  default: string; // 出厂默认文本
  current: string; // 当前生效文本
  customized: boolean; // 是否已有用户覆盖
}

export type GroupName = '今天' | '昨天' | '更早' | '其他';

/** 历史对话栏展示模式:list = 按时间分组平铺;group = 按工作区(项目)分组 */
export type HistoryMode = 'list' | 'group';

/** 快捷键组合(与 KeyboardEvent.code 对应,如 KeyK / Comma / KeyB) */
export interface ShortcutConfig {
  ctrl: boolean;
  alt: boolean;
  shift: boolean;
  meta: boolean;
  code: string;
}

export interface Conversation {
  permissionMode?: Settings['permissionMode'];
  id: string;
  title: string;
  group: GroupName;
  time: string;
  summary: string;
  messages: ChatMessage[];
  /** 对话工作区路径(Go 端登记,状态栏显示;空 = 尚未创建默认工作区) */
  workspace?: string;
  /** 当前对话的思考强度(undefined = 跟随设置中的「新建对话默认思考强度」) */
  thinking?: ThinkingLevel;
  /** 当前对话使用的模型(undefined = 跟随设置中的「默认模型」)。
   *  模型选择是对话级的:在某个对话里切换模型只改这一个对话,不影响其他对话。 */
  model?: string;

  /** Loop 验收开关(仅当前对话):开启后验收 Agent 可按对话权限调用工具;随 UI 状态索引持久化 */
  loopMode?: boolean;
  /** 对话级累计 token 用量(每次请求结束累加,状态栏显示) */
  usage?: ConversationUsage;
  /** 置顶:在历史栏顶部「置顶」分区显示(随 UI 状态索引持久化) */
  pinned?: boolean;
  /** 标题被用户手动重命名过:首条消息的自动标题生成不再覆盖它 */
  titleEdited?: boolean;
  /** 最后活动时刻(ms):发消息 / 回复完成时刷新,启动时按快照保存时刻回填。
   *  历史栏分组模式按它倒序排(最近活动的在前);缺字段的老数据退化用 id 里的创建毫秒。 */
  updatedAt?: number;
  /** 早期对话已压缩为摘要(A1:复用,避免每轮重复压缩)。
   * summary = 摘要文本;count = 已覆盖的「过滤后历史条数」
   * (toHistory 输出口径,即后端跳过前 count 条)。随 UI 状态持久化。 */
  compacted?: { summary: string; count: number };
}

export const GROUP_ORDER: GroupName[] = ['今天', '昨天', '更早', '其他'];

/** 应用设置(设置面板,持久化在 Go settings.json;主题另存 UI 状态镜像用于首帧防闪) */
/** OCR 工具与推理引擎/模型状态(设置界面轮询) */
export interface OCRStatus {
  enabled: boolean;
  installed: boolean;
  downloading: boolean;
  /** 0~100 */
  progress: number;
  error: string;
  dir: string;
}

export interface Settings {
  apiServer: string;
  apiKey: string;
  defaultModel: string; // 默认对话模型(对话界面未显式选择时使用)
  titleModel: string; // 标题/摘要生成模型
  models: string[];
  /** 支持图片输入的模型列表(models 的子集) */
  visionModels: string[];
  /** 读图专用模型:当前模型不支持图片输入时,由它代看图片(取值必须在 visionModels 内;空 = 未配置) */
  visionHelperModel: string;
  /** 压缩专用模型:压缩子 agent 用它(取值必须在 models 内;窗口小于当前对话模型时后端自动回退) */
  compactModel: string;
  /** 协同 agent 专用模型(取值必须在 models 内;空 = 跟随主对话当前模型) */
  collabModel: string;
  loopLevel: 'fast' | 'standard' | 'strict';
  loopRounds: number;
  loopModel: string;
  theme: 'dark' | 'light';
  mascotMode: 'dynamic' | 'static' | 'off';
  userAvatar: string;
  fontFamily: string;
  /** 启动时打开新对话还是恢复上次关闭时的对话 */
  startMode: 'new' | 'last';
  /* ---- 外观(设置重设计 v2:界面字号与气泡字号分离) ---- */
  uiFontSize: number; // 界面字号(px):窗口、侧栏、设置界面
  bubbleFontSize: number; // 气泡字号(px):仅聊天气泡与历史列表
  /* ---- 对话行为 ---- */
  language: string; // 回复语言(注入 system prompt,强制模型使用该语言回复,默认为中文)
  sendShortcut: 'enter' | 'ctrl' | 'shift'; // 发送消息快捷键
  historyLimit: number; // 历史保留条数(0 = 不限制,超限自动清理最旧会话)
  settingsShortcut: ShortcutConfig; // 打开/关闭设置的自定义快捷键(默认 Ctrl+Alt+K)
  /* ---- 生成参数 ---- */
  titleThinking?: ThinkingLevel;
  visionHelperThinking?: ThinkingLevel;
  compactThinking?: ThinkingLevel;
  loopThinking?: ThinkingLevel;
  /** 协同 agent 专用思考强度(空 = 跟随主对话当前思考强度,与 collabModel 相互独立) */
  collabThinking?: ThinkingLevel | '';
  defaultThinking: ThinkingLevel; // 新建对话默认的思考强度(对话界面下拉框只对当前对话生效)
  /** 按模型设置的上下文上限(模型名 → {输入, 输出};0 = 未设置,输入回退内置表、输出不注入限制) */
  modelContexts: ModelContexts;
  /** 上下文压缩阈值(%):上下文占比达到该值后触发压缩(Go 端自动压缩旧消息) */
  compressThreshold: number;
  /** 关闭上下文埋点(关闭后不再向 %AppData%\Felix\logs 写入量化日志) */
  disableCtxLog: boolean;
  /** 关闭性能埋点(关闭后不再记录慢操作/掉帧/长任务,见 utils/perfProbe.ts) */
  disablePerfLog: boolean;
  /* ---- agent 能力(对话自身即 agent) ---- */
  permissionMode: 'auto' | 'ask' | 'yolo'; // 权限模式三档:ask 工作区只读 / auto 工作区读写 / yolo 当前用户权限
  disabledTools: string[]; // 禁用的工具名(内置名或 mcp__server__tool 全名)
  /** 是否启用内置 OCR 工具(默认关闭;启用需下载推理引擎与模型,软件默认不打包) */
  ocrEnabled: boolean;
  /** 同一主对话允许的协同 agent 数上限(0 = 关闭协同 agent 派单;默认 5;设置滑杆的满档见 COLLAB_MAX_AGENTS_CEILING) */
  collabMaxAgents: number;
  disabledSkills: string[]; // 停用的技能名(不进索引、use_skill 拒绝加载;列表照常显示)
  mcpServers: MCPServer[]; // MCP server 配置
  skillDirs: string[]; // skill 目录
  /* ---- 内置 MCP:DeepSeek 网页搜索(进程内运行,按次计费) ---- */
  searchAPIKey: string; // 搜索用密钥(独立于对话密钥;服务地址固定为 DeepSeek 官方)
  disableBuiltinSearch: boolean; // 关闭内置「DeepSeek 网页搜索」
  /* ---- 第三方 MCP:AI 绘图(进程内运行,OpenAI 兼容 images 接口) ---- */
  drawBaseURL: string; // 绘图服务地址(空 = 默认网关)
  disableDraw: boolean;
  drawAPIKey: string; // 绘图密钥(独立于对话/搜索密钥;空 = 不启用绘图工具)
  /** 提示音开关:授权请求/问卷提问/任务完成时播放不同提示音 */
  notifySound: boolean;
  /** 提示音风格(音色):classic 经典 / chime 和弦铃 / marimba 木琴 / bell 铃铛 / soft 柔和 */
  notifySoundStyle: SoundStyle;
  /** 提示音响度(百分比 20~150,100 = 标准):混在其他声音里听不清时可调大 */
  notifyVolume: number;
  /** 遗留字段:自动批准已整体移除,后端保留以保证旧 settings.json 往返不丢键;前端不再读写 */
  autoApproveDefault: boolean;
  /** 平滑流式输出:AI 正文逐字符连续播放;关闭后回到「按整句/短时分批揭示」的旧节奏 */
  smoothStream: boolean;
  /** 保留空分组:开启后分组模式下某项目组的最后一个对话被删除时该组仍保留(可手动移除) */
  keepEmptyGroups: boolean;
  mobileWebEnabled: boolean;
  /** 手机访问口令:开启时随机生成,关闭时清空 */
  mobileWebToken: string;
  /** 上次监听的端口:重启后优先复用,让手机上的链接保持不变 */
  mobileWebPort: number;
}

/** 手机局域网访问的当前状态(Go 绑定返回值) */
export interface MobileWebStatus {
  /** 可用的访问链接(首选在前,含口令):多网卡时一条打不开就试下一条 */
  urls: string[];
  /** 防火墙未放行时的提示;空串表示无需提示 */
  warning: string;
}

/** 协同 agent 数上限的满档(设置里用 0~12 的滑杆,0 = 关闭派单) */
export const COLLAB_MAX_AGENTS_CEILING = 12;
