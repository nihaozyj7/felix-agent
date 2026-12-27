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
 * 「立即发送」(打断当前轮、马上发出这一条)、改写正文或从队列移除。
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
  /** 打断某对话的流(引导无处可投、退回直接发送时用) */
  onStop: (convId: string) => void;
  /** 把引导投递给该对话正在进行的请求(附件随行:附件只把路径清单拼进引导文本);
   *  返回实际注入的文本,null = 当前没有运行中的回复。commit 必须在返回前调用,
   *  让本地备份先于可能并发到达的终态事件建立。 */
  onGuide: (
    convId: string,
    text: string,
    images: PickedImage[],
    files: PickedFile[],
    commit: (injected: string) => void,
  ) => Promise<string | null>;
  /** 引导已登记到本地备份后再更新 UI,避免终态事件先到造成重复普通消息。 */
  onGuideCommitted?: (convId: string, injected: string, item: QueuedSend) => void;
}

const queueId = () => uid('queue');

export function useSendQueue(opts: UseSendQueueOptions) {
  /* 持久化:写节流 800ms,流式期间队列变化不频繁,停顿后落盘一次即可 */
  const [msgQueues, setMsgQueues] = useLocalStorage<Record<string, QueuedSend[]>>('wrc-send-queue', {}, 800);

  /* 已投递出去的引导(键:对话 id + 实际注入文本)→ 原始消息快照(含附件)。
   * 本轮若恰好结束(guidance_lost),退回排队时用它把附件一并带回,
   * 否则用户带着附件的那条引导会变成一条只有正文的排队消息。只在内存里,不持久化。 */
  const guidedItems = new Map<string, QueuedSend>();
  type PendingGuide = { item: QueuedSend; injected: string; canceled: boolean };
  /* InjectGuidance 的 IPC 返回值到达前,后端终态事件也可能先抵达。
   * 先留住原始队列项,等拿到注入文本后再转入 guidedItems。 */
  const pendingGuides = new Map<string, PendingGuide[]>();
  const guideKey = (convId: string, injected: string) => `${convId}\u0000${injected}`;

  const addPendingGuide = (convId: string, item: QueuedSend): PendingGuide => {
    const pending: PendingGuide = { item, injected: '', canceled: false };
    pendingGuides.set(convId, [...(pendingGuides.get(convId) || []), pending]);
    return pending;
  };

  const removePendingGuide = (convId: string, pending: PendingGuide) => {
    const list = pendingGuides.get(convId) || [];
    const kept = list.filter((p) => p !== pending);
    if (kept.length) pendingGuides.set(convId, kept);
    else pendingGuides.delete(convId);
  };

  const takePendingGuided = (convId: string, injected: string): QueuedSend | null => {
    const list = pendingGuides.get(convId) || [];
    const text = injected.trim();
    /* 附件清单会追加在原话后面;未拿到 IPC 返回值时用这个前缀关联。
     * 同时只允许唯一候选,避免并发投递时把错的消息退回。 */
    const candidates = list.filter((p) =>
      p.injected === text || (!p.injected && (p.item.text.trim() === text || text.startsWith(`${p.item.text.trim()}\n`)))
    );
    if (candidates.length !== 1) return null;
    const pending = candidates[0];
    pending.canceled = true;
    removePendingGuide(convId, pending);
    return pending.item;
  };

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

  /** 本轮结束后自动发送队首(对话仍在忙或队列为空则什么都不做) */
  const flushQueue = (convId: string) => {
    if (convBusy(convId)) return;
    const head = queuedFor(convId)[0];
    if (!head) return;
    takeQueued(convId, head.id);
    const rest = queuedFor(convId).length;
    opts.onDispatch(convId, head.text, head.images, head.files || []);
    if (rest > 0) opts.onNotify(`已发送排队消息,还有 ${rest} 条待发送`);
  };

  /**
   * 把某条排队消息改为「引导」投递:不打断本轮(上下文与已生成内容都保留),
   * 引擎在模型下一次请求前把它作为 user 消息追加进消息序列。
   * 带附件也能作为引导:附件与普通发送同构,只把本地路径清单拼进引导文本
   * (不复制、不预读,由模型自行决定 read / view_image)。
   *
   * 返回:
   *   guided — 已投递,模型下一轮就会读到;
   *   sent   — 本轮其实已经结束(没有可投递的请求),退回原来的「立即发送」语义;
   *   kept   — 取不到这条排队消息(已被移出),什么都没做。
   */
  const guideQueued = async (convId: string, queueId: string): Promise<'guided' | 'sent' | 'kept'> => {
    const item = queuedFor(convId).find((q) => q.id === queueId);
    if (!item) return 'kept';
    const images = item.images || [];
    const files = item.files || [];
    takeQueued(convId, queueId);
    const pending = addPendingGuide(convId, { ...item, images, files });
    let committed = false;
    const commit = (injected: string) => {
      if (!injected || committed || pending.canceled) return;
      committed = true;
      pending.injected = injected;
      removePendingGuide(convId, pending);
      /* 必须在 onGuide 返回前登记:后端事件可能在 IPC Promise 完成后立刻发出,
       * 若等 onGuide 返回后才 set, guidance_lost 会把同一条消息当普通消息重发,
       * 随后才显示引导标记,就会出现「引导结束后又发一遍」的错位。 */
      guidedItems.set(guideKey(convId, injected), { ...item, images, files });
      opts.onGuideCommitted?.(convId, injected, { ...item, images, files });
    };
    const injected = await opts.onGuide(convId, item.text, images, files, commit);
    /* guidance_lost 可能已经在 IPC 返回前恢复了这条消息;此时不能再走
     * null 分支 dispatch 一次,也不能把延迟返回值重新记成引导。 */
    if (pending.canceled) return 'guided';
    if (injected) {
      /* 兼容未调用 commit 的宿主回调,但正常路径必须在回调内部 commit。 */
      commit(injected);
      return 'guided';
    }
    removePendingGuide(convId, pending);
    /* 没有运行中的请求:引导无处可投,按「立即发送」发出这条消息 */
    if (convBusy(convId)) opts.onStop(convId);
    opts.onDispatch(convId, item.text, images, files);
    return 'sent';
  };

  /** 引导被模型消费:丢掉它的备份 */
  const dropGuided = (convId: string, injected: string) => {
    guidedItems.delete(guideKey(convId, injected));
  };

  /** 取出并删除某条引导的备份(guidance_lost 退回排队时取回原始附件) */
  const takeGuided = (convId: string, injected: string): QueuedSend | null => {
    const k = guideKey(convId, injected);
    const item = guidedItems.get(k) ?? null;
    guidedItems.delete(k);
    return item;
  };

  /** 该对话仍未被模型消费的引导(注入文本)。用户主动停止时订阅已断,
   *  后端再也发不出 guidance_lost,只能由前端自己把它们退回排队。 */
  const pendingGuided = (convId: string): string[] => {
    const prefix = `${convId}\u0000`;
    const out: string[] = [];
    for (const k of guidedItems.keys()) {
      if (k.startsWith(prefix)) out.push(k.slice(prefix.length));
    }
    /* 还没拿到注入文本的请求无法按事件 key 恢复;停止时先取消它,
     * guideQueued 的 Promise 回来后会看到 canceled 并跳过二次发送。 */
    for (const pending of pendingGuides.get(convId) || []) {
      pending.canceled = true;
      if (pending.injected) out.push(pending.injected);
      else out.push(pending.item.text);
    }
    return out.filter(Boolean);
  };

  /** 删除对话时一并丢弃它的排队消息 */
  const clearQueue = (convId: string) => setQueue(convId, []);

  return { msgQueues, queuedFor, convBusy, enqueueSend, takeQueued, removeQueued, updateQueued, flushQueue, guideQueued, takeGuided, takePendingGuided, dropGuided, pendingGuided, clearQueue };
}
