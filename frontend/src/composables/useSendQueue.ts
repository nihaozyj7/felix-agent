import { ref, type Ref } from 'vue';
import type { Conversation, PickedFile, PickedImage, PickedVideo, QueuedSend } from '../types';

/**
 * 排队发送(从 App.vue 抽出):
 *
 * AI 正在回复(接收中或正在渲染播放)时用户再次发送,不再打断本轮,而是入队;
 * 本轮「全部结束」(done 到达且播放完成 / 出错收尾)后自动发出队首。
 * 排队项可「引导」(不打断本轮,作为纠错消息投递给模型下一次请求)、
 * 「立即发送」(打断当前轮、马上发出这一条)或从队列移除。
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
  /** 打断某对话的流(引导无处可投、退回直接发送时用) */
  onStop: (convId: string) => void;
  /** 把引导投递给该对话正在进行的请求;false = 当前没有运行中的回复 */
  onGuide: (convId: string, text: string) => Promise<boolean>;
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

  /**
   * 把某条排队消息改为「引导」投递:不打断本轮(上下文与已生成内容都保留),
   * 引擎在模型下一次请求前把它作为 user 消息追加进消息序列。
   *
   * 返回:
   *   guided — 已投递,模型下一轮就会读到;
   *   sent   — 本轮其实已经结束(没有可投递的请求),退回原来的「立即发送」语义;
   *   kept   — 带附件(附件必须靠新一轮请求才发得出去),消息留在队列里。
   */
  const guideQueued = async (convId: string, queueId: string): Promise<'guided' | 'sent' | 'kept'> => {
    const item = queuedFor(convId).find((q) => q.id === queueId);
    if (!item) return 'kept';
    const hasAttach = item.images.length > 0 || (item.videos?.length ?? 0) > 0 || (item.files?.length ?? 0) > 0;
    if (hasAttach) {
      opts.onNotify('这条消息带附件,无法作为引导;等本轮结束后会正常发出');
      return 'kept';
    }
    takeQueued(convId, queueId);
    const delivered = await opts.onGuide(convId, item.text);
    if (delivered) return 'guided';
    /* 没有运行中的请求:引导无处可投,按「立即发送」发出这条消息 */
    if (convBusy(convId)) opts.onStop(convId);
    opts.onDispatch(convId, item.text, item.images, item.videos, item.files || []);
    return 'sent';
  };

  /** 删除对话时一并丢弃它的排队消息 */
  const clearQueue = (convId: string) => setQueue(convId, []);

  return { msgQueues, queuedFor, convBusy, enqueueSend, takeQueued, removeQueued, flushQueue, guideQueued, clearQueue };
}
