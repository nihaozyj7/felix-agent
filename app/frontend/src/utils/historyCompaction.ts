import type { ChatMessage, Conversation } from '../types';
import { messageText } from './messageText';

/** 摘要覆盖的是 toHistory 过滤后的消息,不是界面上的气泡。 */
export function inHistory(m: ChatMessage): boolean {
  return m.inContext !== false && Boolean(messageText(m) || (m.role === 'user' && (m.files?.length || m.images?.length)));
}

/** 删除、截断、编辑都保留未改动的消息对象。仅比较已覆盖的前缀,跳过空占位和旧版排除项。 */
export function sameHistoryPrefix(before: ChatMessage[], after: ChatMessage[], count: number): boolean {
  let i = 0, j = 0;
  for (let n = 0; n < count; n++) {
    while (i < before.length && !inHistory(before[i])) i++;
    while (j < after.length && !inHistory(after[j])) j++;
    if (i === before.length || before[i] !== after[j]) return false;
    i++;
    j++;
  }
  return true;
}

/** 后端负责跳过前 count 条。不能把越界计数缩短后复用,否则摘要会带回被截掉的内容。
 *  即使摘要文本为空,已丢弃的历史条数仍然有效。 */
export function compactedForHistory(compacted: Conversation['compacted'], length: number) {
  return compacted && compacted.count > 0 && compacted.count <= length ? compacted : undefined;
}
