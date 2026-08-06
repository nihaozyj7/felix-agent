interface StatusBarProps {
  model: string;
  messageCount: number;
  group: string;
  hasConversation: boolean;
}

export function StatusBar({ model, messageCount, group, hasConversation }: StatusBarProps) {
  return (
    <footer className="statusbar">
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
