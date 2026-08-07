import { FolderIcon } from './icons';

interface StatusBarProps {
  model: string;
  messageCount: number;
  group: string;
  hasConversation: boolean;
  /** 当前对话工作区路径 */
  workspace: string;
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

export function StatusBar({ model, messageCount, group, hasConversation, workspace, onOpenWorkspace }: StatusBarProps) {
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
      <span className="status-saved">
        <span className="status-dot"></span>
        已保存
      </span>
      <span>喵 ~ · {model || '未配置模型'} v2.4</span>
      <div className="statusbar-spacer"></div>
      <span>{hasConversation ? `${messageCount} 条消息 · ${group}` : ''}</span>
    </footer>
  );
}
