import type { ChatMessage } from '../types';
import { TrashIcon } from './icons';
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
  onClear: () => void;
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
    onClear,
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
        <span className="chat-title">{title}</span>
        <span className="model-pill">{model || '未配置模型'}</span>
        <div className="chat-head-spacer"></div>
        <button className="icon-btn" title="清空对话" aria-label="清空对话" onClick={onClear}>
          <TrashIcon />
        </button>
      </div>
      <MessageList
        convId={convId}
        messages={messages}
        showThink={thinking}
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
