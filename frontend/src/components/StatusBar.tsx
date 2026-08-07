import { FolderIcon } from './icons';
import type { ConversationUsage } from '../types';
import { contextLimitFor, fmtTokens } from '../utils/context';

interface StatusBarProps {
  model: string;
  messageCount: number;
  group: string;
  hasConversation: boolean;
  /** 当前对话工作区路径 */
  workspace: string;
  /** 当前对话累计 token 用量(每次请求结束累加) */
  usage?: ConversationUsage;
  /** 上下文数量设置:'auto' = 按内置模型表,数字 = 用户自定义 */
  contextLimit: number | 'auto';
  /** 上下文压缩阈值(%):占比达到后警示(超阈值时 Go 端会自动压缩旧消息) */
  compressThreshold: number;
  /** 点击工作区 → 在资源管理器中打开 */
  onOpenWorkspace: () => void;
}

/** 截断长路径:保留头尾 */
function shortPath(p: string, n = 30): string {
  if (p.length <= n) return p;
  const head = p.slice(0, Math.ceil(n * 0.6));
  const tail = p.slice(-Math.floor(n * 0.4));
  return `${head}…${tail}`;
}

export function StatusBar({
  model,
  messageCount,
  group,
  hasConversation,
  workspace,
  usage,
  contextLimit,
  compressThreshold,
  onOpenWorkspace,
}: StatusBarProps) {
  /* 上下文占比 = 最近一次请求的输入 token ÷ 模型上下文上限
   * (用最近一次而非累计,避免 agent 多轮工具调用时历史重复计入导致占比虚高;
   * 旧数据缺 lastInputTokens 时回退到累计输入) */
  const limit = contextLimitFor(model, contextLimit);
  const used = usage?.inputTokens || 0;
  const lastIn = usage?.lastInputTokens ?? used;
  const pct = limit && limit > 0 ? Math.min(100, (lastIn / limit) * 100) : null;
  const overThreshold = pct !== null && pct >= compressThreshold;
  /* 缓存命中率 = 累计命中输入 token ÷ 累计输入 token */
  const cachePct =
    usage && usage.inputTokens > 0 ? Math.min(100, (usage.cacheHitTokens / usage.inputTokens) * 100) : null;
  /* 有实际用量才显示统计区 */
  const showTokens = !!usage && hasConversation && (usage.inputTokens > 0 || usage.outputTokens > 0);

  return (
    <footer className="statusbar">
      <button
        className="status-ws"
        title={workspace ? `打开工作区: ${workspace}` : '尚未创建工作区'}
        disabled={!workspace}
        onClick={onOpenWorkspace}
      >
        <FolderIcon />
        {workspace ? shortPath(workspace) : '无工作区'}
      </button>
      {showTokens && (
        <span className="status-tokens">
          {pct !== null && (
            <span
              className={`status-ctx${overThreshold ? ' warn' : ''}`}
              title={
                overThreshold
                  ? `上下文占比已达压缩阈值 ${compressThreshold}%,继续对话将自动压缩旧消息`
                  : `上下文占用 ${fmtTokens(lastIn)} / ${fmtTokens(limit!)}`
              }
            >
              上下文 {pct < 10 ? pct.toFixed(1) : Math.round(pct)}%
            </span>
          )}
          <span className="status-sep">·</span>
          <span title="当前对话累计输入 token">输入 {fmtTokens(used)}</span>
          {cachePct !== null && (
            <>
              <span className="status-sep">·</span>
              <span title={`缓存命中 ${fmtTokens(usage!.cacheHitTokens)} / ${fmtTokens(used)}`}>
                缓存 {Math.round(cachePct)}%
              </span>
            </>
          )}
          <span className="status-sep">·</span>
          <span title="累计输出 token(正文 + 思考过程)">
            输出 {fmtTokens(usage!.outputTokens)}
            {usage!.thinkingTokens > 0 && <> (思考 {fmtTokens(usage!.thinkingTokens)})</>}
          </span>
        </span>
      )}
      <div className="statusbar-spacer"></div>
      <span>{hasConversation ? `${messageCount} 条消息 · ${group}` : ''}</span>
    </footer>
  );
}
