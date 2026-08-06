/** 消息内容块(渲染块:p/ul/quote/code/h1-h4/hr/table) */
export type Block =
  | { type: 'p'; text: string }
  | { type: 'h1'; text: string }
  | { type: 'h2'; text: string }
  | { type: 'h3'; text: string }
  | { type: 'h4'; text: string }
  | { type: 'hr' }
  | { type: 'ul'; items: string[] }
  | { type: 'quote'; text: string }
  | { type: 'code'; lang?: string; text: string }
  | { type: 'table'; headers: string[]; rows: string[][] };

/** 模型回复用量指标(流式结束后由 Go 端从 usage 与计时计算) */
export interface ReplyStats {
  promptTokens: number; // 输入 token
  completionTokens: number; // 输出 token
  cacheHitTokens: number; // 缓存命中 token
  cacheMissTokens: number; // 缓存未命中 token
  firstMs: number; // 请求开始 → 首次响应(ms)
  totalMs: number; // 请求开始 → 结束(ms)
}

export interface ChatMessage {
  id: string;
  role: 'user' | 'ai';
  time: string;
  /** AI 思考过程(本地模拟时代遗留,现基本不使用) */
  think?: string;
  /** 旧版块数据(兼容历史 localStorage);新版统一走 text + markdown 渲染 */
  blocks?: Block[];
  /** 用户消息纯文本 / AI 流式累积全文 */
  text?: string;
  /** 正在流式回复中 */
  streaming?: boolean;
  /** 思考内容已全部渲染完成(正文开始播放时置位,用于思考块提前折叠) */
  thinkDone?: boolean;
  /** 是否作为上下文携带给模型(默认 true,上下文管理面板可勾选) */
  inContext?: boolean;
  /** 模型用量指标(仅 AI 消息) */
  stats?: ReplyStats;
}

export type GroupName = '今天' | '昨天' | '更早' | '其他';

export interface Conversation {
  id: string;
  title: string;
  group: GroupName;
  time: string;
  summary: string;
  messages: ChatMessage[];
}

export const GROUP_ORDER: GroupName[] = ['今天', '昨天', '更早', '其他'];

/** 应用设置(设置面板,持久化在 Go settings.json / 浏览器 localStorage) */
export interface Settings {
  apiServer: string;
  apiKey: string;
  defaultModel: string; // 默认对话模型(对话界面未显式选择时使用)
  titleModel: string; // 标题/摘要生成模型
  models: string[];
  fontSize: number;
  theme: 'dark' | 'light';
  fontFamily: string;
  /** 启动时打开新对话还是恢复上次关闭时的对话 */
  startMode: 'new' | 'last';
}
