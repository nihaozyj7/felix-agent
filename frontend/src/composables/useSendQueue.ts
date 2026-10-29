import { ref, type Ref } from 'vue';
import type { Conversation, PickedFile, PickedImage, PickedVideo, QueuedSend } from '../types';

/**
 * 排队发送(从 App.vue 抽出):
 *
 * AI 正在回复(接收中或正在渲染播放)时用户再次发送,不再打断本轮,而是入队;
 * 本轮「全部结束」(done 到达且播放完成 / 出错收尾)后自动发出队首。
 * 排队项可「立即发送」(打断当前轮、马上发出这一条)或从队列移除。
 * 队列按对话隔离、仅存内存(应用重启不保留)。
 */

export interface UseSendQueueOptions {
  /** 正在接收流的对话 id 集合 */
  streamingConvIds: Ref<Set<string>>;
  /** 读取全部对话(用于判断气泡是否仍在渲染播放) */
  conversations: () => Conversation[];
  /** 轻提示 */
  onNotify: (msg: string) => void;
  /** 真正发出请求(由 App 提供,内部走 dispatchSend) */
  onDispatch: (convId: string, text: string, images: PickedImage[], videos: PickedVideo[], files: PickedFile[]) => void;
  /** 打断某对话的流(「立即发送」时用) */
  onStop: (convId: string) => void;
}

let seq = 0;
const queueId = () => `queue-${Date.now()}-${seq++}`;

export function useSendQueue(opts: UseSendQueueOptions) {
  const msgQueues = ref<Record<string, QueuedSend[]>>({});

  /** 指定对话的排队消息(空数组表示没有排队) */
  const queuedFor = (convId: string): QueuedSend[] => msgQueues.value[convId] ?? [];

  /** 该对话是否正忙:接收中,或已 done 但气泡还在渲染播放(streaming 仍为 true) */
  const convBusy = (convId: string): boolean => {
    if (opts.streamingConvIds.value.has(convId)) return true;
    const c = opts.conversations().find((x) => x.id === convId);
    return !!c?.messages.some((m) => m.streaming);
  };

  const setQueue = (convId: string, list: QueuedSend[]) => {
    if (list.length === 0) {
      /* 清空时删掉 key,避免空数组堆积(queuedFor 兜底返回空数组) */
      const next = { ...msgQueues.value };
      delete next[convId];
      msgQueues.value = next;
      return;
    }
    msgQueues.value = { ...msgQueues.value, [convId]: list };
  };

  /** 入队(返回排在第几位,从 1 开始供提示语使用) */
  const enqueueSend = (convId: string, text: string, images: PickedImage[], videos: PickedVideo[] = [], files: PickedFile[] = []): number => {
    const list = [...queuedFor(convId), { id: queueId(), text, images, videos, files }];
    setQueue(convId, list);
    return list.length;
  };

  /** 从队列取出指定项(取不到返回 null) */
  const takeQueued = (convId: string, queueId: string): QueuedSend | null => {
    const list = queuedFor(convId);
    const item = list.find((q) => q.id === queueId);
    if (!item) return null;
    setQueue(
      convId,
      list.filter((q) => q.id !== queueId)
    );
    return item;
  };

  /** 移除一条排队消息(用户放弃发送) */
  const removeQueued = (convId: string, queueId: string) => {
    if (takeQueued(convId, queueId)) opts.onNotify('已移出排队');
  };

  /** 本轮结束后自动发送队首(对话仍在忙或队列为空则什么都不做) */
  const flushQueue = (convId: string) => {
    if (convBusy(convId)) return;
    const head = queuedFor(convId)[0];
    if (!head) return;
    takeQueued(convId, head.id);
    const rest = queuedFor(convId).length;
    opts.onDispatch(convId, head.text, head.images, head.videos, head.files || []);
    if (rest > 0) opts.onNotify(`已发送排队消息,还有 ${rest} 条待发送`);
  };

  /** 立即发送某条排队消息:当前轮还在跑就先打断它(已生成内容保留),然后马上发出这条 */
  const sendQueuedNow = (convId: string, queueId: string) => {
    const item = takeQueued(convId, queueId);
    if (!item) return;
    if (convBusy(convId)) opts.onStop(convId);
    opts.onDispatch(convId, item.text, item.images, item.videos, item.files || []);
  };

  /** 删除对话时一并丢弃它的排队消息 */
  const clearQueue = (convId: string) => setQueue(convId, []);

  return { msgQueues, queuedFor, convBusy, enqueueSend, takeQueued, removeQueued, flushQueue, sendQueuedNow, clearQueue };
}
