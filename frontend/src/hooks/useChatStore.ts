import { useCallback, useEffect, useRef, useState } from 'react';
import type { ChatMessage, Conversation } from '../types';

/**
 * 对话状态持久化 hook(P0 状态分层):
 *
 * 旧实现(useLocalStorage)把全部对话(含所有消息)序列化进 localStorage——
 * 启动同步 JSON.parse、流式期间 debounce 后全量 stringify,对话一大就卡 WebView
 * 主线程。现改为分层:
 *
 *  - localStorage 只存轻量索引 `wrc-chat-index-v1`(conversations 剥离 messages)
 *  - 消息正文走 Go 磁盘:变更时 debounce 调 SaveConversation 落盘(conversation.json),
 *    启动/恢复时按需 LoadConversation 读回(优先 active 对话,其余后台补全)
 *  - 内存中仍保持全部对话(含消息),与旧行为一致——所有 setChat 调用点零改动
 *
 * 浏览器预览模式(无 window.go)回落旧行为:全量 localStorage(预览模式无 Go,
 * 磁盘消息无从读写,仅作为开发期回退)。
 */

const INDEX_KEY = 'wrc-chat-index-v1';
/** 预览模式(无 Go)的全量持久化 key,桌面模式不使用 */
const PREVIEW_KEY = 'wrc-chat-preview-v1';

export interface ChatState {
  conversations: Conversation[];
  activeId: string | null;
}

const makeSeed = (): ChatState => ({ conversations: [], activeId: null });

export function useChatStore() {
  const [chat, setChatRaw] = useState<ChatState>(makeSeed);
  /** 启动恢复完成(索引已读、首帧可渲染;消息可能仍在后台加载) */
  const [restored, setRestored] = useState(false);
  /** convId → 上次已持久化到 Go 的对话对象引用(引用相同 = 未变化,跳过写盘) */
  const lastSavedRef = useRef<Map<string, Conversation>>(new Map());

  /* ---------- 启动:读索引 → 首帧渲染 → 后台加载全部对话消息 ---------- */
  useEffect(() => {
    let cancelled = false;
    const go = window.go;
    const hasGo = !!go?.main?.App?.SaveConversation && !!go?.main?.App?.LoadConversation;
    (async () => {
      /* 1) 读索引;预览模式(无 Go)读自己的全量 key */
      let index: ChatState | null = null;
      try {
        const raw = window.localStorage.getItem(hasGo ? INDEX_KEY : PREVIEW_KEY);
        if (raw) index = JSON.parse(raw) as ChatState;
      } catch {
        /* ignore */
      }
      const base = index && Array.isArray(index.conversations) ? index : makeSeed();
      if (cancelled) return;

      /* 2) 桌面模式:首帧消息先置空,后台从 Go 补全。
       * 预览模式:直接使用现有消息(全量数据)。 */
      const needLoad = hasGo;
      setChatRaw({
        conversations: base.conversations.map((c) => ({
          ...c,
          messages: needLoad ? ([] as ChatMessage[]) : (c.messages || []),
        })),
        activeId: base.activeId,
      });

      /* 3) 桌面模式:后台加载所有对话消息(active 优先,其余顺序补全;失败跳过不影响首帧)。
       * 若加载时该对话已被用户抢先写入(内存有消息),不覆盖而是合并:
       * 磁盘旧消息 + 内存新消息按 id 去重(内存优先),避免旧消息丢失。 */
      if (needLoad) {
        const ids = base.conversations.map((c) => c.id);
        const ordered = base.activeId ? [base.activeId, ...ids.filter((i) => i !== base.activeId)] : ids;
        for (const id of ordered) {
          if (cancelled) return;
          try {
            const snap = await go!.main.App.LoadConversation(id);
            const msgs = Array.isArray(snap?.messages) ? (snap.messages as ChatMessage[]) : [];
            if (cancelled) return;
            setChatRaw((prev) => ({
              ...prev,
              conversations: prev.conversations.map((c) => {
                if (c.id !== id) return c;
                if (c.messages.length === 0) return { ...c, messages: msgs };
                /* 用户已抢先写入:合并,内存消息按 id 优先 */
                const memIds = new Set(c.messages.map((m) => m.id));
                return { ...c, messages: [...msgs.filter((m) => !memIds.has(m.id)), ...c.messages] };
              }),
            }));
          } catch {
            /* ignore */
          }
        }
      }
      if (cancelled) return;
      setRestored(true);
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  /* ---------- 变更 → debounce 持久化(索引→localStorage,消息→Go 磁盘) ---------- */
  useEffect(() => {
    if (!restored) return;
    const id = window.setTimeout(() => persist(chat), 400);
    return () => window.clearTimeout(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chat, restored]);

  const persist = useCallback((state: ChatState) => {
    const go = window.go;
    const hasGo = !!go?.main?.App?.SaveConversation;

    /* 浏览器预览模式(无 Go):回落旧行为,全量存 */
    if (!hasGo) {
      try {
        window.localStorage.setItem(PREVIEW_KEY, JSON.stringify(state));
      } catch {
        /* ignore */
      }
      return;
    }

    /* 桌面模式:索引(剥离消息)写 localStorage —— 轻量,供启动秒恢复侧栏 */
    try {
      window.localStorage.setItem(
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
    for (const id of Array.from(lastSavedRef.current.keys())) {
      if (!alive.has(id)) lastSavedRef.current.delete(id);
    }
    for (const c of state.conversations) {
      const prev = lastSavedRef.current.get(c.id);
      if (prev === c) continue; // 引用未变 → 跳过
      const empty = !c.messages || c.messages.length === 0;
      if (!prev && empty) continue; // 全新空对话不落盘
      go.main.App.SaveConversation(c.id, c.title, c.summary, (c.messages || []) as unknown)
        .then((res) => {
          /* 成功才记录:失败(工作区未就绪等)不标记,下次变更重试 */
          if (res && res.ok) lastSavedRef.current.set(c.id, c);
        })
        .catch(() => undefined);
    }
  }, []);

  /** setChat 与 useState 的 setter 签名一致(可传函数或值),仅替换持久化层 */
  const setChat = useCallback(
    (updater: ChatState | ((prev: ChatState) => ChatState)) => {
      setChatRaw((prev) => (typeof updater === 'function' ? (updater as (p: ChatState) => ChatState)(prev) : updater));
    },
    []
  );

  return { chat, setChat, restored };
}
