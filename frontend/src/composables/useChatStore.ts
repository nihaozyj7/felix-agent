import { ref, shallowRef, watch, onMounted } from 'vue';
import type { ChatMessage, Conversation } from '../types';
import { getItem, setItem, flushUIStore } from '../utils/uiStore';

/**
 * 对话状态持久化 composable(React useChatStore 的 Vue 版,P0 状态分层):
 *
 *  - 轻量索引 `wrc-chat-index-v1`(conversations 剥离 messages)存后端 UI 状态存储
 *    (%AppData%\Felix\uistate\,见 utils/uiStore.ts)——不再用 WebView2 的 localStorage,
 *    避免换 exe 名后索引「消失」
 *  - 消息正文走 Go 磁盘:变更时 debounce 调 SaveConversation 落盘(%AppData%\Felix\conversations\,工作区外),
 *    启动/恢复时按需 LoadConversation 读回(优先 active 对话,其余后台补全)
 *  - 内存中仍保持全部对话(含消息),与旧行为一致——所有 setChat 调用点零改动
 */

const INDEX_KEY = 'wrc-chat-index-v1';

export interface ChatState {
  conversations: Conversation[];
  activeId: string | null;
}

const makeSeed = (): ChatState => ({ conversations: [], activeId: null });

/** 让出主线程直到浏览器空闲(用户正在拖动/点击时会顺延);无 requestIdleCallback 时退化为短定时器 */
function nextIdle(): Promise<void> {
  return new Promise((resolve) => {
    const ric = (
      window as unknown as { requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number }
    ).requestIdleCallback;
    /* timeout 兜底:用户持续交互导致一直不空闲时,最坏 300ms 也推进一个对话 */
    if (typeof ric === 'function') ric(() => resolve(), { timeout: 300 });
    else window.setTimeout(resolve, 40);
  });
}

export function useChatStore() {
  const chat = shallowRef<ChatState>(makeSeed());
  /** 启动恢复完成(索引已读、首帧可渲染;消息可能仍在后台加载) */
  const restored = ref(false);
  /** 索引中记录的激活会话(上次关闭时):首帧不直接恢复,交由 App 按启动模式决定 */
  const lastActiveId = ref<string | null>(null);
  /** convId → 上次已持久化到 Go 的对话对象引用(引用相同 = 未变化,跳过写盘) */
  const lastSavedRef = new Map<string, Conversation>();
  /** 索引中「消息尚未从磁盘读回」的对话 id:启动分批加载期间不参与写盘,
   *  否则内存里的空 messages 会把磁盘历史覆盖成空对话 */
  const pending = new Set<string>();

  let cancelled = false;

  /* ---------- 启动:读索引 → 首帧渲染 → 后台加载全部对话消息 ---------- */
  onMounted(() => {
    const go = window.go;
    (async () => {
      /* 1) 读索引(桌面环境必有 Go;无 Go 时消息无从读写,仅空会话)。
       * 索引由 uiStore 提供:启动时已从后端预热(首次升级会自动迁移旧 localStorage)。 */
      let index: ChatState | null = null;
      try {
        const raw = getItem(INDEX_KEY);
        if (raw) index = JSON.parse(raw) as ChatState;
      } catch {
        /* ignore */
      }
      const base = index && Array.isArray(index.conversations) ? index : makeSeed();
      if (cancelled) return;

      /* 2) 首帧消息先置空,后台从 Go 补全。
       * 注意:首帧 activeId 一律置 null——上次会话的恢复由 App 按启动模式
       * (startMode=new 不恢复 / last 恢复)在 settings 加载后决定,避免
       * "new 模式先闪现上次会话再切走"的启动闪烁。 */
      chat.value = {
        conversations: base.conversations.map((c) => ({ ...c, messages: [] as ChatMessage[] })),
        activeId: null,
      };
      lastActiveId.value = base.activeId;

      /* 3) 后台加载对话消息:当前会话立即加载(首帧体验优先),其余在浏览器空闲时
       * 逐个补全——requestIdleCallback 在用户拖动/点击期间会让路,不会和首帧
       * 抢主线程(过去「一口气加载全部对话」正是刚启动时拖窗口不跟手的原因)。
       * 若加载时该对话已被用户抢先写入(内存有消息),不覆盖而是合并:
       * 磁盘旧消息 + 内存新消息按 id 去重(内存优先),避免旧消息丢失。 */
      const ids = base.conversations.map((c) => c.id);
      const ordered = base.activeId ? [base.activeId, ...ids.filter((i) => i !== base.activeId)] : ids;
      for (const id of ordered) pending.add(id);

      /** 读回单个对话的消息(active 优先与顺序补全都走这里) */
      const loadOne = async (id: string) => {
        try {
          const snap = await go!.main.App.LoadConversation(id);
          const msgs = Array.isArray(snap?.messages) ? (snap.messages as ChatMessage[]) : [];
          if (cancelled) return;
          const prev = chat.value;
          chat.value = {
            ...prev,
            conversations: prev.conversations.map((c) => {
              if (c.id !== id) return c;
              if (c.messages.length === 0) return { ...c, messages: msgs };
              /* 用户已抢先写入:合并,内存消息按 id 优先 */
              const memIds = new Set(c.messages.map((m) => m.id));
              return { ...c, messages: [...msgs.filter((m) => !memIds.has(m.id)), ...c.messages] };
            }),
          };
        } catch {
          /* ignore */
        } finally {
          pending.delete(id);
        }
      };

      if (ordered.length) {
        await loadOne(ordered[0]); // 当前会话:立即
        if (cancelled) return;
      }
      for (const id of ordered.slice(1)) {
        await nextIdle();
        if (cancelled) return;
        await loadOne(id);
      }
      if (cancelled) return;
      restored.value = true;
    })();
  });

  /* ---------- 变更 → debounce 持久化(索引→后端 UI 状态,消息→Go 磁盘) ---------- */
  let persistTimer: number | undefined;
  watch(chat, () => {
    if (!restored.value) return;
    window.clearTimeout(persistTimer);
    persistTimer = window.setTimeout(() => persist(chat.value), 400);
  });

  const persist = (state: ChatState) => {
    const go = window.go;
    /* 无 Go(纯浏览器预览):消息无从读写,跳过持久化 */
    if (!go?.main?.App?.SaveConversation) return;

    /* 索引(剥离消息)写 UI 状态存储(后端 %AppData%\Felix\uistate\)——
     * 轻量,供启动恢复侧栏;与 exe 名无关,改名/换 exe 不会丢。 */
    try {
      setItem(
        INDEX_KEY,
        JSON.stringify({
          conversations: state.conversations.map((c) => ({ ...c, messages: [] })),
          activeId: state.activeId,
        })
      );
    } catch {
      /* ignore */
    }

    /* 消息正文按「引用变化」逐个对话写盘。
     * 新对话且无消息 → 不落盘;曾保存过但内容变了(含被清空) → 写盘覆盖。
     * 写盘成功才记录引用;失败不记录,下次变更会重试。 */
    const alive = new Set(state.conversations.map((c) => c.id));
    for (const id of Array.from(lastSavedRef.keys())) {
      if (!alive.has(id)) lastSavedRef.delete(id);
    }
    for (const c of state.conversations) {
      if (pending.has(c.id)) continue; // 消息还没从磁盘读回:写盘会把历史覆盖成空对话
      const prev = lastSavedRef.get(c.id);
      if (prev === c) continue; // 引用未变 → 跳过
      const empty = !c.messages || c.messages.length === 0;
      if (!prev && empty) continue; // 全新空对话不落盘
      /* 落盘前剥掉只在播放期有意义的字段:view 是流式播放视图(已播正文的截断副本),
   * 只给渲染层用;流式期间 400ms 停顿就会 debounce 落盘,带着它写磁盘让 payload 近乎翻倍,
   * 重启后还会残留半截播放视图。收尾时播放器会置 view: undefined,这里再兜一道
   * (关窗时正处在播放中,内存里仍有 view)。
   * 保留 streaming:启动修复逻辑靠它识别「上次异常退出留下的没跑完的气泡」。 */
  const messageForDisk = (m: ChatMessage): ChatMessage => (m.view === undefined ? m : { ...m, view: undefined });
  go.main.App.SaveConversation(c.id, c.title, c.summary, (c.messages || []).map(messageForDisk) as unknown)
        .then((res) => {
          /* 成功才记录:失败(工作区未就绪等)不标记,下次变更重试 */
          if (res && res.ok) lastSavedRef.set(c.id, c);
        })
        .catch(() => undefined);
    }
  };

  /* 关闭窗口/切后台:跳过 400ms debounce 立即写一次,避免「刚改完标题/新建对话
   * 就关窗口」丢掉最后一次变更;中断/出错时 App 也会主动调用同一个 flushNow。 */
  const flushNow = () => {
    if (!restored.value) return;
    window.clearTimeout(persistTimer);
    persist(chat.value);
    flushUIStore();
  };

  window.addEventListener('pagehide', flushNow);

  /** setChat 与 useState 的 setter 签名一致(可传函数或值),仅替换持久化层 */
  const setChat = (updater: ChatState | ((prev: ChatState) => ChatState)) => {
    chat.value = typeof updater === 'function' ? (updater as (p: ChatState) => ChatState)(chat.value) : updater;
  };

  return { chat, setChat, restored, lastActiveId, flushNow };
}
