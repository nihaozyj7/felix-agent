import { useEffect, useRef, useState } from 'react';
import type { KeyboardEvent as ReactKeyboardEvent } from 'react';
import { AttachIcon, ChevronDownIcon, ContextIcon, NavIcon, SendIcon, StopIcon } from './icons';

/** token 预估:每字折算系数 */
const TOKEN_PER_CHAR = 0.9;

interface ComposerProps {
  model: string;
  modelOptions: string[];
  thinking: boolean;
  streaming: boolean;
  /** 最近一次模型返回的上下文 token 数(用于输入框 token 预估) */
  contextTokens: number;
  /** 发送消息快捷键模式:enter=回车 / ctrl=Ctrl+回车 / shift=Shift+回车 */
  sendShortcut: 'enter' | 'ctrl' | 'shift';
  onModelChange: (name: string) => void;
  onThinkingChange: (on: boolean) => void;
  onOpenContext: () => void;
  /** 对话导航浮层开关 */
  onToggleNav: () => void;
  onSend: (text: string) => void;
  onStop: () => void;
  onAttach: () => void;
}

export function Composer({
  model,
  modelOptions,
  thinking,
  streaming,
  contextTokens,
  sendShortcut,
  onModelChange,
  onThinkingChange,
  onOpenContext,
  onToggleNav,
  onSend,
  onStop,
  onAttach,
}: ComposerProps) {
  const [text, setText] = useState('');
  const taRef = useRef<HTMLTextAreaElement>(null);

  const trimmed = text.trim();
  const estTokens = contextTokens + Math.round(trimmed.length * TOKEN_PER_CHAR);

  /* 自动增高:上限 228px(10 行),与 CSS max-height 保持一致 */
  useEffect(() => {
    const ta = taRef.current;
    if (!ta) return;
    ta.style.height = 'auto';
    ta.style.height = Math.min(ta.scrollHeight, 228) + 'px';
  }, [text]);

  /* 打开应用时自动聚焦输入框 */
  useEffect(() => {
    taRef.current?.focus();
  }, []);

  const submit = () => {
    if (!trimmed) return;
    onSend(trimmed);
    setText('');
  };

  /** 按发送快捷键模式判断 Enter 是否触发发送;换行键始终是其余两个修饰键组合 */
  const isSendEnter = (e: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    const { ctrlKey, shiftKey } = e;
    if (sendShortcut === 'ctrl') return ctrlKey && !shiftKey;
    if (sendShortcut === 'shift') return !ctrlKey && shiftKey;
    return !ctrlKey && !shiftKey; // enter:裸回车发送
  };

  const sendHintText =
    sendShortcut === 'enter'
      ? 'Enter 发送 · Ctrl+Enter / Shift+Enter 换行'
      : sendShortcut === 'ctrl'
        ? 'Ctrl+Enter 发送 · Enter / Shift+Enter 换行'
        : 'Shift+Enter 发送 · Enter / Ctrl+Enter 换行';

  return (
    <div className="composer-wrap">
      <div className="composer-tools">
        <span className="model-wrap">
          <select
            className="model-select"
            value={model}
            onChange={(e) => onModelChange(e.target.value)}
            aria-label="选择模型"
          >
            {modelOptions.length === 0 && (
              <option value="" disabled>
                未配置模型,请到设置添加
              </option>
            )}
            {modelOptions.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
          <ChevronDownIcon />
        </span>
        <span
          className="composer-meta"
          title="预计 token = 当前上下文(最近一次请求实际输入,与状态栏一致)+ 输入字数 × 0.9"
        >
          {trimmed.length > 0 && `${trimmed.length} 字 · `}预计 {estTokens} token
        </span>
        <div className="spacer"></div>
        <button
          className="clear-ctx-btn"
          title="查看对话记录,点击跳转到对应消息"
          aria-label="对话导航"
          onClick={onToggleNav}
        >
          <NavIcon />
          对话导航
        </button>
        <button
          className="clear-ctx-btn"
          title="管理发送给模型的上下文"
          aria-label="上下文管理"
          onClick={onOpenContext}
        >
          <ContextIcon />
          上下文管理
        </button>
        <label className="thinking-switch" title="只对当前对话生效:开启后该对话请求模型进行深度思考(是否展示思考内容由回复中是否存在思考过程决定)">
          <input
            type="checkbox"
            checked={thinking}
            onChange={(e) => onThinkingChange(e.target.checked)}
            aria-label="思考模式"
          />
          <span className="sw-track"></span>
          <span>思考模式</span>
        </label>
      </div>
      <div className="composer">
        <button className="attach-btn" title="附加文件" aria-label="附加文件" onClick={onAttach}>
          <AttachIcon />
        </button>
        <div className="composer-input-wrap">
          <textarea
            ref={taRef}
            rows={1}
            placeholder="和喵喵聊聊想法,或粘贴一段文字让它帮你润色…"
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && isSendEnter(e)) {
                e.preventDefault();
                submit();
              }
            }}
          />
          <span className={`composer-inner-hint ${text ? 'hidden' : ''}`}>{sendHintText}</span>
        </div>
        <button
          className={`send-btn ${streaming ? 'stop' : ''}`}
          aria-label={streaming ? '停止生成' : '发送消息'}
          title={streaming ? '停止生成' : '发送'}
          disabled={!streaming && !trimmed}
          onClick={streaming ? onStop : submit}
        >
          {streaming ? <StopIcon /> : <SendIcon />}
        </button>
      </div>
    </div>
  );
}
