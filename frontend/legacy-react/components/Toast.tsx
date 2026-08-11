import { useEffect, useState } from 'react';
import { CheckIcon } from './icons';

interface ToastProps {
  message: string | null;
}

/** Toast 通知:message 变化时滑入,2.2s 后淡出并移除(与原型一致) */
export function Toast({ message }: ToastProps) {
  const [state, setState] = useState<{ text: string; leaving: boolean } | null>(null);

  useEffect(() => {
    if (!message) return;
    setState({ text: message, leaving: false });
    const t1 = window.setTimeout(() => setState((s) => (s ? { ...s, leaving: true } : s)), 2200);
    const t2 = window.setTimeout(() => setState(null), 2600);
    return () => {
      window.clearTimeout(t1);
      window.clearTimeout(t2);
    };
  }, [message]);

  if (!state) return null;

  return (
    <div className={`toast ${state.leaving ? 'out' : ''}`}>
      <CheckIcon style={{ color: 'var(--success)' }} />
      <span>{state.text}</span>
    </div>
  );
}
