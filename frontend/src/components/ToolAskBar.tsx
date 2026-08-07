import { BotIcon } from './icons';
import { toolLabel, formatToolArgs } from '../utils/toolNames';

export interface ToolAsk {
  callId: string;
  tool: string;
  args: string;
}

interface ToolAskBarProps {
  ask: ToolAsk | null;
  onAnswer: (callId: string, allow: boolean) => void;
}

/** 工具授权悬浮条:显示在输入框上方。危险工具(如执行命令)授权时阻塞调用链,
 * 模型暂停等待用户决定(允许一次 / 拒绝)。参数按工具类型可读化展示,不显示原始 JSON。 */
export function ToolAskBar({ ask, onAnswer }: ToolAskBarProps) {
  if (!ask) return null;
  const rows = formatToolArgs(ask.tool, ask.args);

  return (
    <div className="toolask-bar" role="alertdialog" aria-label="工具授权请求">
      <div className="toolask-bar-main">
        <span className="toolask-bar-title">
          <BotIcon /> 等待授权 · {toolLabel(ask.tool)}
        </span>
        <span className="toolask-bar-hint">已暂停生成,等待你的决定</span>
        <div className="toolask-bar-args">
          {rows.map((r, i) => (
            <div key={i} className="toolask-arg-row">
              <span className="toolask-arg-label">{r.label}</span>
              <span className="toolask-arg-value">{r.value}</span>
            </div>
          ))}
        </div>
      </div>
      <div className="toolask-bar-actions">
        <button className="btn-outline" onClick={() => onAnswer(ask.callId, false)}>
          拒绝
        </button>
        <button className="btn-primary" onClick={() => onAnswer(ask.callId, true)}>
          允许一次
        </button>
      </div>
    </div>
  );
}
