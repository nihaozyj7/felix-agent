import type { ChatMessage, Conversation } from '../types';
import type { SendPromptOptions } from './useStreamRequest';
import { compactedForHistory } from '../utils/historyCompaction';
import type { WailsChatMessage } from '../wails.d';
import { resumeHistory } from '../utils/resumeHistory';

type ReplayMode = 'regenerate' | 'reanswer' | 'continue';
interface ReplayActions {
  stopConvStream: (id: string) => void;
  findConversation: (id: string) => Conversation | undefined;
  truncate: (id: string, end: number) => void;
  toHistory: (messages: ChatMessage[]) => WailsChatMessage[];
  toastMsg: (text: string) => void;
  sendPrompt: (id: string, text: string, options: SendPromptOptions) => void;
}

/** 重答从用户消息发起,重生成和继续从 AI 气泡发起。只有继续保留原气泡和工具往返。 */
export function useMessageReplay(actions: ReplayActions) {
  const replay = (mode: ReplayMode, id: string, messageId: string) => {
    actions.stopConvStream(id);
    const conv = actions.findConversation(id);
    if (!conv) return;
    const { messages } = conv;
    const index = messages.findIndex((m) => m.id === messageId);
    if (index < 0) return;
    const resume = mode === 'continue';
    if (resume && index !== messages.length - 1) {
      actions.toastMsg('这条回复之后已有新内容,无法继续;请用「重新生成」');
      return;
    }

    const end = mode === 'reanswer' ? index + 1 : index;
    const prefix = messages.slice(0, end);
    let user: ChatMessage | undefined;
    for (let i = end - 1; i >= 0; i--) {
      if (prefix[i].role === 'user') {
        user = prefix[i];
        break;
      }
    }
    if (!user) {
      if (resume) actions.toastMsg('找不到本轮的用户消息,无法继续;请用「重新生成」');
      return;
    }
    const prompt = user.text || '';
    if (!resume && !prompt) return;
    const history = actions.toHistory(prefix);
    // 续写重建的工具往返不属于原始历史,不能用它们凑足摘要覆盖条数。
    const compacted = compactedForHistory(conv.compacted, history.length);
    if (resume) {
      history.push(...resumeHistory(messages[index]));
      actions.toastMsg('已重发被中断的那次请求,已完成的步骤保留');
    } else {
      actions.truncate(id, end);
    }
    // 继续时历史末尾已有用户消息或工具结果,不能再追加一次输入。
    actions.sendPrompt(id, resume ? '' : prompt, {
      appendUser: false,
      isFirst: false,
      history,
      ...(compacted ? { compacted } : {}),
      images: (user.images || []).map(({ path, name }) => ({ path, name, dataUri: '', error: '' })),
      files: (user.files || []).map(({ path, name, isDir }) => ({ path, name, isDir: !!isDir })),
      ...(resume ? { resumeMsgId: messageId, loopOriginal: user.text } : {}),
    });
  };
  return {
    regenerate: (id: string, msg: string) => replay('regenerate', id, msg),
    reanswer: (id: string, msg: string) => replay('reanswer', id, msg),
    continueReply: (id: string, msg: string) => replay('continue', id, msg),
  };
}
