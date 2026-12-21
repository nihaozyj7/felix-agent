import { ref, shallowRef, watch, onMounted } from 'vue';
import type { ChatMessage, Conversation } from '../types';
import { getItem, setItem, flushUIStore } from '../utils/uiStore';
import { messagesForDisk } from '../utils/diskMessages';
import { snapshotStamp } from '../utils/ids';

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

      /* 2.5) 工作区回填(后端为准):UI 索引里的 workspace 只是镜像,丢了就会「状态栏显示
       * 无工作区、历史栏归到临时对话组」,而对话其实一直在自己的工作区里干活(工具与
       * system prompt 只认 workspace\index.json)。丢失来源通常是旧版本/外部工具写回索引
       * 时丢字段,这里每次都按后端登记重建,坏一次也能自愈。 */
      try {
        const reg = await go?.main?.App?.RegisteredWorkspaces?.();
        if (cancelled) return;
        if (reg) {
          const prevWs = chat.value;
          const patched = prevWs.conversations.map((c) => {
            const backend = (reg[c.id] || '').trim();
            return backend && backend !== c.workspace ? { ...c, workspace: backend } : c;
          });
          if (patched.some((c, i) => c !== prevWs.conversations[i])) {
            chat.value = { ...prevWs, conversations: patched };
          }
        }
      } catch {
        /* 读不到就沿用索引里的旧值(下一次启动再试) */
      }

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
          /* 历史对话的侧栏时间用快照「最近保存时刻」回填,不再显示首次创建时刻:
           * 快照里 time 形如 "YYYY-MM-DD HH:MM"(见 git.go writeConvSnapshot),取 HH:MM。
           * R1 之前建的老对话索引里存的是创建时刻,而快照每次完成都会重写,更接近
           * 「最后一次完成」。空快照(没保存过)不回填,保留创建时刻;跨天只改显示
           * 文本,group 分组由数据自带、不在此重算。 */
          const hhmm = typeof snap?.time === 'string' ? snap.time.slice(-5) : '';
          /* 同一份快照时刻顺手回填排序用的 updatedAt(历史栏分组按最后活动时间倒序):
           * time 是 "YYYY-MM-DD HH:MM" 的本地时刻,换成 Date.parse 能认的 ISO 形式;
           * 解析失败(空快照 / 格式异常)不回填,排序退化到 id 里的创建毫秒。 */
          const savedAt = typeof snap?.time === 'string' ? Date.parse(snap.time.replace(' ', 'T')) : NaN;
          if (cancelled) return;
          const prev = chat.value;
          let loadedConv: Conversation | null = null;
          let pureLoad = false;
          chat.value = {
            ...prev,
            conversations: prev.conversations.map((c) => {
              if (c.id !== id) return c;
              /* 取「内存里已有的」与「快照保存时刻」中较新的一个:启动期间用户已经动过的
               * 对话不该被旧快照时刻排到后面去 */
              const updatedPatch = Number.isFinite(savedAt) ? { updatedAt: Math.max(c.updatedAt ?? 0, savedAt) } : {};
              /* 显示时间只在「快照时刻不旧于内存里的最后活动时刻」时才回填:启动后用户
               * 抢先给该对话发了消息时,内存里已是新时刻,旧快照不该把它盖回去。 */
              const freshSnap = !Number.isFinite(savedAt) || savedAt >= (c.updatedAt ?? 0);
              const timePatch = freshSnap && /^\d{2}:\d{2}$/.test(hhmm) ? { time: hhmm } : {};
              if (c.messages.length === 0) {
                pureLoad = true;
                loadedConv = { ...c, messages: msgs, ...timePatch, ...updatedPatch };
                return loadedConv;
              }
              /* 用户已抢先写入:合并,内存消息按 id 优先 */
              const memIds = new Set(c.messages.map((m) => m.id));
              return {
                ...c,
                messages: [...msgs.filter((m) => !memIds.has(m.id)), ...c.messages],
                ...timePatch,
                ...updatedPatch,
              };
            }),
          };
          /* 纯读盘恢复且内容与磁盘一致:登记为已保存,避免 restored 后的首轮
           * persist 把每个对话全量重写一遍(启动时的 IPC/序列化/写盘大头)。
           * 有内存合并的对话不登记,让它按需落盘。 */
          if (pureLoad && loadedConv) lastSavedRef.set(id, loadedConv);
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
      /* 其余对话按小批恢复:每个空闲回调最多加载 BATCH 个(之前一次只加载 1 个,
       * 对话多时要等几十秒才恢复完),同时避免一次性占用整帧。 */
      const RESTORE_BATCH = 6;
      for (let i = 1; i < ordered.length; i += RESTORE_BATCH) {
        await nextIdle();
        if (cancelled) return;
        await Promise.all(ordered.slice(i, i + RESTORE_BATCH).map((id) => loadOne(id)));
      }
      if (cancelled) return;
      restored.value = true;
    })();
  });

  /* ---------- 变更 → debounce 持久化(索引→后端 UI 状态,消息→Go 磁盘) ---------- */
  let persistTimer: number | undefined;
  /** 流式期间的周期检查点定时器(见 STREAM_CHECKPOINT_MS) */
  let checkpointTimer: number | undefined;
  watch(chat, () => {
    if (!restored.value) return;
    window.clearTimeout(persistTimer);
    persistTimer = window.setTimeout(() => persist(chat.value), 400);
    scheduleStreamCheckpoint(STREAM_CHECKPOINT_FIRST_MS);
  });

  /* ---------- 流式期间的周期落盘检查点 ----------
   * 流式中的对话平时不自动落盘(见 persist 里的跳过规则:每帧序列化 + 跨 IPC 写盘会卡)。
   * 正常收尾有「streaming=false」的变更兜底,但进程被强杀/崩溃/OOM 时没有任何收尾事件,
   * pagehide 也不会触发 —— 磁盘上留着的还是这一轮开始前的快照:用户刚发的消息与整段
   * 回复(可能已经跑了几十分钟工具循环)凭空消失,重开就像这轮对话没发生过。
   * 这里按固定间隔把流式中的对话也存一份:落盘的 streaming 气泡会被启动修复标成
   * 「本轮回复已中断」并给出「继续」(App.vue 的 chatRestored 修复),已完成的工具
   * 轮次原样保留。间隔不能太小(一次几 MB 的序列化 + 写盘),丢最后几秒的增量可接受。 */
  const STREAM_CHECKPOINT_MS = 5000;
  /** 流刚开始的那一次检查点要快:用户消息刚落盘前被杀,整条消息就没了 */
  const STREAM_CHECKPOINT_FIRST_MS = 1000;

  const anyStreaming = (s: ChatState): boolean => s.conversations.some((c) => c.messages?.some((m) => m.streaming));

  /** 安排一个周期检查点(已挂起 / 没有流式对话时不安排;收尾后不再续期) */
  const scheduleStreamCheckpoint = (delayMs: number) => {
    if (checkpointTimer != null || cancelled) return;
    if (!anyStreaming(chat.value)) return;
    checkpointTimer = window.setTimeout(() => {
      checkpointTimer = undefined;
      if (cancelled || !restored.value) return;
      if (!anyStreaming(chat.value)) return; // 已收尾:交给收尾那次普通落盘
      void persist(chat.value, true);
      scheduleStreamCheckpoint(STREAM_CHECKPOINT_MS);
    }, delayMs);
  };

  /** 落盘:索引写 UI 状态存储,消息正文按「引用变化」逐个对话写盘。
   *  force=false 时跳过仍在流式输出的对话(见下方说明);force=true 时连它们也写,
   *  用于关窗/退出与流式期间的周期检查点(见 STREAM_CHECKPOINT_MS)。返回写盘 Promise 的聚合。 */
  const persist = (state: ChatState, force = false): Promise<void> => {
    const go = window.go;
    /* 无 Go(纯浏览器预览):消息无从读写,跳过持久化 */
    if (!go?.main?.App?.SaveConversation) return Promise.resolve();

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
    const jobs: Promise<unknown>[] = [];
    for (const c of state.conversations) {
      if (pending.has(c.id)) continue; // 消息还没从磁盘读回:写盘会把历史覆盖成空对话
      /* 流式输出期间不自动写盘:每帧 patch 会重置 400ms 防抖,但模型思考/等工具的
       * 停顿超过 400ms 就会把整份大对话序列化 + 跨 IPC 写盘,造成卡顿。
       * 收尾(streaming=false)、停止/出错都会触发新变更并显式 flush,不会丢数据。
       * force 时照写:关窗/退出(那一刻之后不会再有收尾变更)与流式期间的周期检查点
       * (STREAM_CHECKPOINT_MS,进程被强杀时靠它保住这一轮),不写就整段丢。 */
      if (!force && c.messages?.some((m) => m.streaming)) continue;
      const prev = lastSavedRef.get(c.id);
      if (prev === c) continue; // 引用未变 → 跳过
      const empty = !c.messages || c.messages.length === 0;
      if (!prev && empty) continue; // 全新空对话不落盘
      jobs.push(
        go.main.App.SaveConversation(
          c.id,
          c.title,
          c.summary,
          /* 快照时刻用该对话自己的最后活动时刻(不是写盘瞬间):启动时会给每个对话都补写一次,
           * 传 now 会把所有对话的时间刷成同一个开机时刻(历史栏时间全一样)。 */
          snapshotStamp(c.updatedAt),
          messagesForDisk(c.messages || []) as unknown
        )
          .then((res) => {
            /* 成功才记录:失败(工作区未就绪等)不标记,下次变更重试 */
            if (res && res.ok) lastSavedRef.set(c.id, c);
          })
          .catch(() => undefined)
      );
    }
    return Promise.all(jobs).then(() => undefined);
  };

  /* 关闭窗口/切后台:跳过 400ms debounce 立即写一次,避免「刚改完标题/新建对话
   * 就关窗口」丢掉最后一次变更;中断/出错时 App 也会主动调用同一个 flushNow。
   * force 用于关窗/退出:此刻连正在流式输出、平时不自动写盘的对话也要写下去
   * (否则重启后索引里只剩一条空对话,用户消息和已生成的半截回复一起消失)。
   * 返回写盘聚合 Promise:退出前需要等写完再放行(宿主一退出进程就没了)。 */
  const flushNow = (opts?: { force?: boolean }): Promise<void> => {
    if (!restored.value) return Promise.resolve();
    window.clearTimeout(persistTimer);
    const p = persist(chat.value, !!opts?.force);
    const ui = flushUIStore();
    return Promise.all([p, ui]).then(() => undefined);
  };

  /* 关窗/刷新/切后台:强制写一次(含流式中的对话);WebView 销毁前 IPC 未必来得及
   * 回来,真正可靠的退出前落盘走 App 的「仍然关闭」→ beforeQuit */
  window.addEventListener('pagehide', () => void flushNow({ force: true }));

  /** setChat 与 useState 的 setter 签名一致(可传函数或值),仅替换持久化层 */
  const setChat = (updater: ChatState | ((prev: ChatState) => ChatState)) => {
    chat.value = typeof updater === 'function' ? (updater as (p: ChatState) => ChatState)(chat.value) : updater;
  };

  return { chat, setChat, restored, lastActiveId, flushNow };
}
