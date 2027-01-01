import type { ChatMessage } from '../types';

/**
 * 落盘/版本快照前的消息裁剪(纯数据变换,不修改入参)。
 *
 * 对话快照有两条落盘路径,都必须走这里:
 *  1. `useChatStore` 的 debounce 自动保存 → `SaveConversation`
 *  2. 回复结束后自动提交版本 → `CommitWorkspace`(工作区快照)
 *
 * 剥掉只在播放期有意义的字段:`view` 是流式播放视图(已播正文的截断副本),
 * 只给渲染层用;流式期间 400ms 停顿就会 debounce 落盘,带着它写磁盘让 payload
 * 近乎翻倍,重启后还会残留半截播放视图。收尾时播放器会置 `view: undefined`,
 * 这里再兜一道(关窗时正处在播放中,内存里仍有 view)。
 *
 * 注意保留 `streaming`:启动修复逻辑靠它识别「上次异常退出留下的没跑完的气泡」。
 */
export const messageForDisk = (m: ChatMessage): ChatMessage => (m.view === undefined ? m : { ...m, view: undefined });

/** 批量版本:只处理带 view 的消息,未受影响的元素保持原引用 */
export const messagesForDisk = (list: ChatMessage[]): ChatMessage[] => list.map(messageForDisk);
