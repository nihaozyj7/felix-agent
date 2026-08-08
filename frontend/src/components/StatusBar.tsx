import { ChatBubbleIcon, CompressIcon, ContextGaugeIcon, ContextIcon, FolderIcon, TokenIcon } from './icons'
import type { ConversationUsage } from '../types'
import { contextLimitFor, fmtTokens } from '../utils/context'

interface StatusBarProps {
  model: string
  messageCount: number
  group: string
  hasConversation: boolean
  /** 当前对话工作区路径 */
  workspace: string
  /** 当前对话累计 token 用量(每次请求结束累加) */
  usage?: ConversationUsage
  /** 上下文数量设置:'auto' = 按内置模型表,数字 = 用户自定义 */
  contextLimit: number | 'auto'
  /** 上下文压缩阈值(%):占比达到后警示(超阈值时 Go 端会自动压缩旧消息) */
  compressThreshold: number
  /** 点击工作区 → 在资源管理器中打开 */
  onOpenWorkspace: () => void
}

/** 截断长路径:保留头尾 */
function shortPath(p: string, n = 30): string {
  if (p.length <= n) return p
  const head = p.slice(0, Math.ceil(n * 0.6))
  const tail = p.slice(-Math.floor(n * 0.4))
  return `${head}…${tail}`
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
  const limit = contextLimitFor(model, contextLimit)
  const used = usage?.inputTokens || 0
  const lastIn = usage?.lastInputTokens ?? used
  const pct = limit && limit > 0 ? Math.min(100, (lastIn / limit) * 100) : null
  /* 阈值附近(阈值-10% 至阈值)为警示区,达到阈值进入超限态 */
  const warnZone = compressThreshold - 10
  const ctxState = pct === null ? null : pct >= compressThreshold ? 'over' : pct >= warnZone ? 'warn' : 'ok'
  /* 缓存命中率 = 累计命中输入 token ÷ 累计输入 token */
  const cachePct =
    usage && usage.inputTokens > 0 ? Math.min(100, (usage.cacheHitTokens / usage.inputTokens) * 100) : null
  /* 有实际用量才显示统计区 */
  const showTokens = !!usage && hasConversation && (usage.inputTokens > 0 || usage.outputTokens > 0)
  const totalTokens = (usage?.inputTokens || 0) + (usage?.outputTokens || 0)

  return (
    <footer className="statusbar">
      {/* 左区:工作区路径 */ }
      <div className="sb-left">
        <button
          className="sb-item sb-path"
          title={ workspace ? `打开工作区: ${workspace}` : '尚未创建工作区' }
          disabled={ !workspace }
          onClick={ onOpenWorkspace }
        >
          <FolderIcon />
          <span className="num mono">{ workspace ? shortPath(workspace) : '无工作区' }</span>
        </button>
      </div>

      {/* 右区:用量信息(纯状态显示,不可点击) */ }
      <div className="sb-right">
        {/* 消息数 */ }
        <span
          className="sb-item sb-static"
          title={ hasConversation ? `当前对话共 ${messageCount} 条消息 · ${group}` : '尚未创建对话' }
        >
          <ChatBubbleIcon />
          <span className="num mono">{ messageCount }</span>
          <span className="lbl">消息</span>
        </span>

        { pct !== null && (
          <>
            <span className="sb-sep" />

            {/* 上下文占用 + 阈值(三态:正常/接近阈值/超限) */ }
            <span
              className={ `sb-item sb-static sb-ctx ${ctxState === 'ok' ? '' : ctxState}` }
              title={
                ctxState === 'over'
                  ? `上下文占用已达压缩阈值 ${compressThreshold}%,继续对话将自动压缩旧消息`
                  : ctxState === 'warn'
                    ? `上下文占用接近压缩阈值(当前 ${Math.round(pct)}% / 阈值 ${compressThreshold}%)`
                    : `上下文占用 ${fmtTokens(lastIn)} / ${fmtTokens(limit!)}(${Math.round(pct)}%)`
              }
            >
              <ContextGaugeIcon />
              <span className="num mono">{ Math.round(pct) }%</span>
              <span className="ctx-bar">
                <span className="ctx-fill" style={ { width: `${Math.round(pct)}%` } } />
                <span className="ctx-tick" style={ { left: `${compressThreshold}%` } } />
              </span>
              <span className="num mono ctx-thr">{ Math.round(compressThreshold) }%</span>
              <span className="pulse-dot" />
            </span>
          </>
        ) }

        { showTokens && (
          <>
            <span className="sb-sep" />

            {/* 缓存命中率(在总用量左侧):命中输入 token ÷ 累计输入 token */ }
            { cachePct !== null && (
              <span
                className="sb-item sb-static"
                title={
                  `缓存命中率 ${Math.round(cachePct)}%` +
                  `\n命中 ${fmtTokens(usage!.cacheHitTokens)} / 输入 ${fmtTokens(usage!.inputTokens)}`
                }
              >
                <ContextIcon />
                <span className="num mono">{ Math.round(cachePct) }%</span>
                <span className="lbl">缓存命中</span>
              </span>
            ) }

            <span className="sb-sep" />
            {/* token 总消耗 */ }
            <span
              className="sb-item sb-static"
              title={
                `模型累计消耗 ${totalTokens.toLocaleString('en-US')} tokens` +
                `\n输入 ${used.toLocaleString('en-US')}` +
                (cachePct !== null
                  ? `(缓存命中 ${Math.round(cachePct)}% / ${fmtTokens(usage!.cacheHitTokens)})`
                  : '') +
                ` · 输出 ${(usage!.outputTokens || 0).toLocaleString('en-US')}` +
                (usage!.thinkingTokens > 0 ? `(思考 ${fmtTokens(usage!.thinkingTokens)})` : '')
              }
            >
              <TokenIcon />
              <span className="num mono">{ fmtTokens(totalTokens) }</span>
              <span className="lbl">tokens</span>
            </span>
          </>
        ) }

        {/* 压缩提示(达到阈值时出现,仅提示不可点击) */ }
        { ctxState === 'over' && (
          <span className="compress-btn visible" title="上下文占用已达阈值,继续对话将自动压缩旧消息">
            <CompressIcon />
            压缩上下文
          </span>
        ) }
      </div>
    </footer>
  )
}
