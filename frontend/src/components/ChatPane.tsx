import { useState } from 'react';
import type { ChatMessage, ThinkingLevel } from '../types';
import type { WailsWorkspaceDiff } from '../wails.d';
import { segmentsToText } from '../streamModel';
import { ChatBubbleIcon, FolderIcon, HistoryIcon, NavIcon, PanelLeftCloseIcon, PanelLeftOpenIcon, TrashIcon } from './icons';
import { MessageList } from './MessageList';
import { FileChangesCard } from './FileChangesCard';
import { Composer } from './Composer';
import { ToolAskBar } from './ToolAskBar';
import type { ToolAsk } from './ToolAskBar';

interface ChatPaneProps {
  convId: string;
  title: string;
  model: string;
  modelOptions: string[];
  messages: ChatMessage[];
  thinking: ThinkingLevel;
  streaming: boolean;
  /** 流式回复的渲染播放速率(字符/秒):该模型最近 3 条回复的平均输出速度 */
  streamRate: number;
  contextTokens: number;
  /** 发送消息快捷键模式(透传给输入区) */
  sendShortcut: 'enter' | 'ctrl' | 'shift';
  /** 左侧历史记录面板是否折叠 */
  sidebarCollapsed: boolean;
  /** 对话结束自动 diff(仅本轮展示;convId 与当前对话匹配时渲染在消息流末尾) */
  convDiff?: { convId: string; diff: WailsWorkspaceDiff } | null;
  onToggleSidebar: () => void;
  onClear: () => void;
  onNew: () => void;
  onModelChange: (name: string) => void;
  onThinkingChange: (level: ThinkingLevel) => void;
  onOpenContext: () => void;
  onSend: (text: string) => void;
  onStop: () => void;
  onAttach: () => void;
  /** 打开文件夹(分叉对话并设为工作区) */
  onOpenFolder: () => void;
  /** 打开版本历史(回退对话与代码) */
  onHistory: () => void;
  /** 保存展示附件到用户选择位置 */
  onSaveAttachment: (path: string) => void;
  /** 读取附件内容(HTML 预览) */
  onReadAttachment: (path: string) => Promise<string | null>;
  /** 获取附件 HTML 本地预览 URL(相对资源可加载) */
  onReadInlineHtml: (path: string) => Promise<string | null>;
  /** 整批附件另存为一个文件夹 */
  onSaveFolder: (group: string, paths: string[]) => void;
  /** 工具授权请求(输入框上方悬浮条) */
  toolAsk: ToolAsk | null;
  onAnswerToolAsk: (callId: string, allow: boolean) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  onEditMsg: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  onOpenPath: (path: string) => void;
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
    streamRate,
    contextTokens,
    sendShortcut,
    sidebarCollapsed,
    convDiff,
    onToggleSidebar,
    onClear,
    onNew,
    onModelChange,
    onThinkingChange,
    onOpenContext,
    onSend,
    onStop,
    onAttach,
    onOpenFolder,
    onHistory,
    onSaveAttachment,
    onReadAttachment,
    onReadInlineHtml,
    onSaveFolder,
    toolAsk,
    onAnswerToolAsk,
    onRegenerate,
    onFork,
    onEditMsg,
    onDeleteMsg,
    onReanswer,
    onOpenPath,
  } = props;

  /* 对话导航浮层开关 */
  const [navOpen, setNavOpen] = useState(false);

  /** 跳转到指定消息并关闭导航(平滑滚动由 CSS scroll-behavior 提供) */
  const jumpToMsg = (id: string) => {
    setNavOpen(false);
    document.getElementById(`msg-${id}`)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  };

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
        <button className="icon-btn" title="打开文件夹(分叉对话,设为工作区)" aria-label="打开文件夹" onClick={onOpenFolder}>
          <FolderIcon />
        </button>
        <button className="icon-btn" title="版本历史(回退对话与代码)" aria-label="版本历史" onClick={onHistory}>
          <HistoryIcon />
        </button>
        <button className="icon-btn" title="清空对话" aria-label="清空对话" onClick={onClear}>
          <TrashIcon />
        </button>
        <button className="icon-btn" title="新建对话" aria-label="新建对话" onClick={onNew}>
          <ChatBubbleIcon />
        </button>
      </div>
      <MessageList
        convId={convId}
        messages={messages}
        streaming={streaming}
        streamRate={streamRate}
        onSaveAttachment={onSaveAttachment}
        onReadAttachment={onReadAttachment}
        onReadInlineHtml={onReadInlineHtml}
        onSaveFolder={onSaveFolder}
        onRegenerate={onRegenerate}
        onFork={onFork}
        onEditMsg={onEditMsg}
        onDeleteMsg={onDeleteMsg}
        onReanswer={onReanswer}
        onOpenPath={onOpenPath}
        footer={convDiff && convDiff.convId === convId ? <FileChangesCard diff={convDiff.diff} /> : undefined}
      />
      {navOpen && (
        <>
          <div className="msg-nav-backdrop" onClick={() => setNavOpen(false)} />
          <div className="msg-nav">
            <div className="msg-nav-head">对话记录({messages.length})</div>
            <div className="msg-nav-list scroll">
              {messages.length === 0 ? (
                <div className="msg-nav-empty">暂无消息</div>
              ) : (
                messages.map((m) => (
                  <button key={m.id} className="msg-nav-item" onClick={() => jumpToMsg(m.id)}>
                    <span className={`msg-nav-role ${m.role}`}>{m.role === 'user' ? '我' : 'AI'}</span>
                    <span className="msg-nav-text">
                      {m.role === 'user' ? m.text || '(空)' : segmentsToText(m.segments) || m.text || '(空回复)'}
                    </span>
                  </button>
                ))
              )}
            </div>
          </div>
        </>
      )}
      <ToolAskBar ask={toolAsk} onAnswer={onAnswerToolAsk} />
      <Composer
        model={model}
        modelOptions={modelOptions}
        thinking={thinking}
        streaming={streaming}
        contextTokens={contextTokens}
        sendShortcut={sendShortcut}
        onModelChange={onModelChange}
        onThinkingChange={onThinkingChange}
        onOpenContext={onOpenContext}
        onToggleNav={() => setNavOpen((v) => !v)}
        onSend={onSend}
        onStop={onStop}
        onAttach={onAttach}
      />
    </main>
  );
}
