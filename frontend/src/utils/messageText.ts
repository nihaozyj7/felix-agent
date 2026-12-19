/**
 * 一条消息的正文文本(全应用唯一口径)。
 *
 * 用户消息取 text;AI 消息按「段模型 → blocks(旧数据只有 markdown 块) → text」逐级兜底。
 * 发送给模型的上下文(useConversations.toWailsMsg)、导航抽屉预览、导航刻度摘要、
 * 全局搜索必须都调用这个函数:任何一处少一层 blocks 兜底,只存 blocks 的旧消息在
 * 发给模型时有内容、在界面里却显示为空或搜不到。
 */
import type { ChatMessage } from '../types';
import { segmentsToText } from '../streamModel';
import { blocksToText } from './markdown';

export function messageText(m: ChatMessage): string {
  if (m.role === 'user') return m.text || '';
  return segmentsToText(m.segments) || blocksToText(m.blocks || []) || m.text || '';
}
