import type { ChatMessage } from '../types';
import { PanelLeftCloseIcon, PanelLeftOpenIcon, PlusIcon, TrashIcon } from './icons';
import { MessageList } from './MessageList';
import { Composer } from './Composer';

interface ChatPaneProps {
  convId: string;
  title: string;
  model: string;
  modelOptions: string[];
  messages: ChatMessage[];
  thinking: boolean;
  streaming: boolean;
  contextTokens: number;
  /** 左侧历史记录面板是否折叠 */
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  onClear: () => void;
  onNew: () => void;
  onModelChange: (name: string) => void;
  onThinkingChange: (on: boolean) => void;
  onOpenContext: () => void;
  onSend: (text: string) => void;
  onStop: () => void;
  onAttach: () => void;
  onRegenerate: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  onEditMsg: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
}

export function ChatPane(props: ChatPaneProps) {
  const {
    convId,
    title,
    model,
    modelOptions,
    messages,
    thinking,
    streaming,
    contextTokens,
    sidebarCollapsed,
    onToggleSidebar,
    onClear,
    onNew,
    onModelChange,
    onThinkingChange,
    onOpenContext,
    onSend,
    onStop,
    onAttach,
    onRegenerate,
    onFork,
    onEditMsg,
    onDeleteMsg,
    onReanswer,
  } = props;

  return (
    <main className="chat">
      <div className="chat-head">
        <button
          className="icon-btn"
          title={sidebarCollapsed ? '展开历史记录 (Ctrl+B)' : '折叠历史记录 (Ctrl+B)'}
          aria-label={sidebarCollapsed ? '展开历史记录' : '折叠历史记录'}
          onClick={onToggleSidebar}
        >
          {sidebarCollapsed ? <PanelLeftOpenIcon /> : <PanelLeftCloseIcon />}
        </button>
        <span className="chat-title">{title}</span>
        <div className="chat-head-spacer"></div>
        <button className="icon-btn" title="清空对话" aria-label="清空对话" onClick={onClear}>
          <TrashIcon />
        </button>
        <button className="icon-btn" title="新建对话" aria-label="新建对话" onClick={onNew}>
          <PlusIcon />
        </button>
      </div>
      <MessageList
        convId={convId}
        messages={messages}
        onChip={onSend}
        onRegenerate={onRegenerate}
        onFork={onFork}
        onEditMsg={onEditMsg}
        onDeleteMsg={onDeleteMsg}
        onReanswer={onReanswer}
      />
      <Composer
        model={model}
        modelOptions={modelOptions}
        thinking={thinking}
        streaming={streaming}
        contextTokens={contextTokens}
        onModelChange={onModelChange}
        onThinkingChange={onThinkingChange}
        onOpenContext={onOpenContext}
        onSend={onSend}
        onStop={onStop}
        onAttach={onAttach}
      />
    </main>
  );
}
