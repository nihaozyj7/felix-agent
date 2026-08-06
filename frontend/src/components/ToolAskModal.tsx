import { BotIcon, CloseIcon } from './icons';

export interface ToolAsk {
  callId: string;
  tool: string;
  args: string;
}

interface ToolAskModalProps {
  ask: ToolAsk | null;
  onAnswer: (callId: string, allow: boolean) => void;
}

/** 工具调用权限确认(permissionMode=ask 时,Go 端等待前端答复) */
export function ToolAskModal({ ask, onAnswer }: ToolAskModalProps) {
  if (!ask) return null;
  let argsText = '';
  try {
    const parsed = JSON.parse(ask.args);
    argsText = JSON.stringify(parsed, null, 2);
  } catch {
    argsText = ask.args;
  }
  return (
    <div className="overlay" onClick={ () => onAnswer(ask.callId, false) }>
      <div className="dialog toolask-dialog" onClick={ (e) => e.stopPropagation() }>
        <div className="dialog-head">
          <span className="toolask-title">
            <BotIcon /> 工具调用请求
          </span>
          <button className="icon-btn" aria-label="拒绝" onClick={ () => onAnswer(ask.callId, false) }>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body">
          <div className="toolask-tool">
            <code>{ ask.tool }</code>
            <span className="set-hint">当前为 ask 权限模式,写操作需要你的确认</span>
          </div>
          <pre className="toolask-args">{ argsText }</pre>
        </div>
        <div className="toolask-actions">
          <button className="btn-outline" onClick={ () => onAnswer(ask.callId, false) }>
            拒绝
          </button>
          <button className="btn-primary" onClick={ () => onAnswer(ask.callId, true) }>
            允许执行
          </button>
        </div>
      </div>
    </div>
  );
}
