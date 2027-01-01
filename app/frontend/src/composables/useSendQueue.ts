import type { Ref } from 'vue';
import type { Conversation, PickedFile, PickedImage, QueuedSend } from '../types';
import { useLocalStorage } from './useLocalStorage';
import { uid } from '../utils/ids';

/**
 * 排队发送(从 App.vue 抽出):
 *
 * AI 正在回复(接收中或正在渲染播放)时用户再次发送,不再打断本轮,而是入队;
 * 本轮「全部结束」(done 到达且播放完成 / 出错收尾)后自动发出队首。
 * 排队项可「引导」(不打断本轮,作为纠错消息投递给模型下一次请求)、
 * 改写正文或从队列移除。
 *
 * 队列按对话隔离并持久化到 uistate(`wrc-send-queue`):关闭窗口后未发出的消息仍在,
 * 下次打开照着队列继续发(重启后对话不再处于「忙」,按钮从「引导」变回「发送」)。
 * 持久化前把附件快照里的大字段(dataUri / thumb)清掉——发送时用的是路径,
 * 完整 base64 存进 uistate 会让状态文件膨胀到几十 MB。
 */

/** 附件快照只留路径与名称(与聊天消息里的附件同构),供持久化与发送共用 */
function normalizeQueued(q: QueuedSend): QueuedSend {
  return {
    id: q.id,
    ...(q.manual ? { manual: true } : {}),
    text: q.text,
    images: (q.images || []).map((i) => ({ path: i.path, name: i.name, dataUri: '', error: '' })),
    files: (q.files || []).map((f) => ({ path: f.path, name: f.name, isDir: !!f.isDir })),
  };
}

export interface UseSendQueueOptions {
  /** 正在接收流的对话 id 集合 */
  streamingConvIds: Ref<Set<string>>;
  /** 读取全部对话(用于判断气泡是否仍在渲染播放) */
  conversations: () => Conversation[];
  /** 轻提示 */
  onNotify: (msg: string) => void;
  /** 真正发出请求(由 App 提供,内部走 dispatchSend) */
  onDispatch: (convId: string, text: string, images: PickedImage[], files: PickedFile[]) => void;
}

const queueId = () => uid('queue');

export function useSendQueue(opts: UseSendQueueOptions) {
  /* 持久化:写节流 800ms,流式期间队列变化不频繁,停顿后落盘一次即可 */
  const [msgQueues, setMsgQueues] = useLocalStorage<Record<string, QueuedSend[]>>('wrc-send-queue', {}, 800);

  /* 读到旧数据时先洗一遍:早期版本会把 dataUri/thumb 一起写进来 */
  const cleaned: Record<string, QueuedSend[]> = {};
  for (const [cid, list] of Object.entries(msgQueues.value || {})) {
    if (!Array.isArray(list) || list.length === 0) continue;
    cleaned[cid] = list.map(normalizeQueued);
  }
  msgQueues.value = cleaned;

  /** 指定对话的排队消息(空数组表示没有排队) */
  const queuedFor = (convId: string): QueuedSend[] => msgQueues.value[convId] ?? [];

  /** 该对话是否正忙:接收中,或已 done 但气泡还在渲染播放(streaming 仍为 true) */
  const convBusy = (convId: string): boolean => {
    if (opts.streamingConvIds.value.has(convId)) return true;
    const c = opts.conversations().find((x) => x.id === convId);
    return !!c?.messages.some((m) => m.streaming);
  };

  const setQueue = (convId: string, list: QueuedSend[]) => {
    const next = { ...msgQueues.value };
    /* 清空时删掉 key,避免空数组堆积(queuedFor 兜底返回空数组) */
    if (list.length === 0) delete next[convId];
    else next[convId] = list;
    setMsgQueues(next);
  };

  /** 入队(返回排在第几位,从 1 开始供提示语使用) */
  const enqueueSend = (convId: string, text: string, images: PickedImage[], files: PickedFile[] = []): number => {
    const list = [...queuedFor(convId), normalizeQueued({ id: queueId(), text, images, files })];
    setQueue(convId, list);
    return list.length;
  };

  /** 改写一条排队消息的正文(位置不变;空文本视为放弃修改,返回 false) */
  const updateQueued = (convId: string, queueId: string, text: string): boolean => {
    const t = text.trim();
    const list = queuedFor(convId);
    if (!t || !list.some((q) => q.id === queueId)) return false;
    setQueue(convId, list.map((q) => (q.id === queueId ? { ...q, text: t } : q)));
    return true;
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

  /** 本轮结束后自动发送第一条普通消息(对话仍在忙或队列为空则什么都不做) */
  const flushQueue = (convId: string) => {
    if (convBusy(convId)) return;
    const head = queuedFor(convId).find((item) => !item.manual);
    if (!head) return;
    takeQueued(convId, head.id);
    const rest = queuedFor(convId).filter((item) => !item.manual).length;
    opts.onDispatch(convId, head.text, head.images, head.files || []);
    if (rest > 0) opts.onNotify(`已发送排队消息,还有 ${rest} 条待发送`);
  };

  /** 本轮没读到的引导保留原始正文与附件，不参与自动出队。 */
  const keepGuides = (convId: string, items: QueuedSend[]) => {
    if (!items.length) return;
    setQueue(convId, [...queuedFor(convId), ...items.map(item => ({ ...item, manual: true }))]);
    opts.onNotify('引导未进入本轮，已保留，需手动发送');
  };

  /** 删除对话时一并丢弃它的排队消息 */
  const clearQueue = (convId: string) => setQueue(convId, []);

  return { msgQueues, queuedFor, convBusy, enqueueSend, takeQueued, removeQueued, updateQueued, flushQueue, keepGuides, clearQueue };
}
