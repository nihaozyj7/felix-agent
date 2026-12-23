import { computed, ref, type ShallowRef } from 'vue';
import type { ChatState } from './useChatStore';
import type { ChatMessage, Conversation, Seg } from '../types';
import type { WailsChatMessage, WailsUsage, WailsWorkspaceDeleteImpact } from '../wails.d';
import { messageText } from '../utils/messageText';
import { condenseConclusion } from '../utils/historyCondense';
import { nowTime, uid } from '../utils/ids';
import { perfMark } from '../utils/perfProbe';

/**
 * 会话增删改与消息补丁(从 App.vue 抽出):
 *
 * - 新建对话(默认工作区 / 复用当前工作区 / 打开文件夹)
 * - 删除对话(先探测工作区影响,必要时交浮层确认)
 * - 消息补丁与会话级用量累计、转模型对话记录
 */

export interface UseConversationsOptions {
  /** 会话状态 */
  chat: ShallowRef<ChatState>;
  /** 会话状态更新器(useChatStore 提供,内部负责 debounce 持久化) */
  setChat: (updater: ChatState | ((prev: ChatState) => ChatState)) => void;
  /** 轻提示 */
  onNotify: (msg: string) => void;
  /** 新建对话后回调(把焦点交给输入框) */
  onAfterNew: () => void;
  /** 删除对话前的清理(停止流式、丢弃排队消息等) */
  onBeforeDelete: (convId: string) => void;
  /** 新建对话是否默认开启「自动批准」(取设置里的「自动批准模式」) */
  autoApproveByDefault?: () => boolean;
}

export function useConversations(opts: UseConversationsOptions) {
  const conversations = computed(() => opts.chat.value.conversations);
  const active = computed(() => conversations.value.find((c) => c.id === opts.chat.value.activeId) || null);

  const selectConv = (id: string) => {
    /* 归因打点:切换对话会挂载整份消息列表(大对话是最重的一次同步渲染) */
    if (id !== opts.chat.value.activeId) perfMark('open-conv');
    opts.setChat((s) => ({ ...s, activeId: id }));
  };

  /** 为新对话登记默认工作区文件夹(Go 端创建 %AppData%\Felix\workspace\<id>),回填路径 */
  const ensureConvWorkspace = (convId: string) => {
    const go = window.go;
    if (!go?.main?.App?.CreateWorkspace) return;
    go.main.App.CreateWorkspace(convId)
      .then((path: string) => {
        if (path) patchConv(convId, { workspace: path });
      })
      .catch(() => undefined);
  };

  /** 构造一个对话对象(工作区异步登记;对话自身即 agent,无独立 agent);
   *  「自动批准模式」开启时,新对话一律默认带上 autoApprove */
  const makeConv = (id: string, extra: Partial<Conversation> = {}): Conversation => ({
    id,
    title: '新对话',
    group: '今天',
    time: nowTime(),
    summary: '开始一段新的对话',
    messages: [],
    updatedAt: Date.now(),
    ...(opts.autoApproveByDefault?.() ? { autoApprove: true } : {}),
    ...extra,
  });

  const newConv = () => {
    const id = uid();
    const conv = makeConv(id);
    opts.setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    ensureConvWorkspace(id);
    opts.onAfterNew();
  };

  /* 在指定工作区新建对话:创建全新空对话(不复用旧对话内容)。
   * src 可以是:
   *   - 组内任一对话 id(历史栏项目组头的「新建对话」按钮):复用该对话所在的工作区;
   *   - 工作区路径(历史栏的「空分组」:组里已没有对话可当来源):按路径登记;
   *   - 缺省(或不是字符串,如按钮事件对象):用当前激活对话的工作区。 */
  const newConvInWorkspace = (src?: string) => {
    const arg = typeof src === 'string' ? src.trim() : '';
    const byId = arg ? conversations.value.find((c) => c.id === arg) : null;
    /* 不是已知对话 id → 当作工作区路径(空分组下新建) */
    const wsPath = arg && !byId ? arg : '';
    const cur = byId || (wsPath ? null : active.value);
    const id = uid();
    const conv = makeConv(id, { workspace: cur?.workspace || wsPath || '' });
    opts.setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    const go = window.go;
    if (wsPath && go?.main?.App?.ReuseWorkspacePath) {
      go.main.App.ReuseWorkspacePath(id, wsPath)
        .then((path: string) => {
          if (path) patchConv(id, { workspace: path });
        })
        .catch(() => undefined);
    } else if (cur?.id && go?.main?.App?.ReuseWorkspace) {
      /* 后端把新对话登记到当前对话的同一工作区路径(懒创建/复用) */
      go.main.App.ReuseWorkspace(id, cur.id)
        .then((path: string) => {
          if (path) patchConv(id, { workspace: path });
        })
        .catch(() => undefined);
    } else {
      /* 无当前对话(或预览模式)时退化为新建默认工作区 */
      ensureConvWorkspace(id);
    }
    opts.onNotify(wsPath ? '已在该项目下新建对话' : cur?.id ? '已在当前工作区新建对话' : '已新建对话');
    opts.onAfterNew();
  };

  /* 删除对话:先探测工作区影响。工作区是内置默认工作区且里面还有文件时,
   * 删除会把这些工作内容一并删掉 → 弹浮层让用户确认;否则直接删除。 */
  const pendingDelete = ref<{ id: string; title: string; impact: WailsWorkspaceDeleteImpact } | null>(null);

  /** 真正执行删除:立即从列表移除(磁盘清理由 Go 端在后台进行) */
  const doDeleteConv = (id: string) => {
    opts.onBeforeDelete(id);
    opts.setChat((s) => {
      const rest = s.conversations.filter((c) => c.id !== id);
      const nextActive = s.activeId === id ? (rest.length ? rest[0].id : null) : s.activeId;
      return { conversations: rest, activeId: nextActive };
    });
    window.go?.main?.App?.DeleteWorkspace(id).catch(() => undefined);
    opts.onNotify('已删除对话');
  };

  const deleteConv = (id: string) => {
    const conv = conversations.value.find((c) => c.id === id);
    const title = conv ? conv.title || '新对话' : '新对话';
    const inspect = window.go?.main?.App?.InspectWorkspaceForDelete;
    if (!inspect) {
      /* 浏览器预览模式:没有工作区可删,直接移除 */
      doDeleteConv(id);
      return;
    }
    inspect(id)
      .then((impact) => {
        /* 仅在「内置工作区 + 未被其它对话复用 + 有文件」时提示,避免无谓打扰 */
        if (impact?.managed && !impact.shared && impact.files > 0) {
          pendingDelete.value = { id, title, impact };
          return;
        }
        doDeleteConv(id);
      })
      .catch(() => doDeleteConv(id));
  };

  /** 确认删除(浮层里的「仍要删除」) */
  const confirmDeleteConv = () => {
    const p = pendingDelete.value;
    pendingDelete.value = null;
    if (p) doDeleteConv(p.id);
  };

  const patchConv = (id: string, patch: Partial<Conversation>) => {
    opts.setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) => (c.id === id ? { ...c, ...patch } : c)),
    }));
  };

  /** 重命名对话:标记 titleEdited,让首条消息的自动标题生成不再覆盖用户改的名字 */
  const renameConv = (id: string, title: string) => {
    const t = (title || '').trim();
    if (!t) return;
    patchConv(id, { title: t, titleEdited: true });
    opts.onNotify('已重命名对话');
  };

  /** 置顶 / 取消置顶:置顶的对话在历史栏顶部单独分区显示(只改标记,不动列表顺序) */
  const togglePinConv = (id: string) => {
    const cur = conversations.value.find((c) => c.id === id);
    if (!cur) return;
    const next = !cur.pinned;
    patchConv(id, { pinned: next });
    opts.onNotify(next ? '已置顶对话' : '已取消置顶');
  };

  /** 打开文件夹:选择目录 → 创建新工作区与新对话(全新对话,不复用旧对话内容) */
  const openFolder = async () => {
    const go = window.go;
    if (!go?.main?.App?.OpenWorkspaceFolder) {
      opts.onNotify('浏览器预览模式不支持打开文件夹');
      return;
    }
    const res = await go.main.App.OpenWorkspaceFolder();
    if (res.error) {
      if (res.error !== '已取消') opts.onNotify(res.error);
      return;
    }
    const conv = makeConv(res.convId, { workspace: res.path });
    opts.setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: res.convId }));
    opts.onNotify('已打开文件夹,创建了新对话');
  };

  /* ---------- 消息补丁辅助 ---------- */

  /** 消息集合变化后的会话更新:compacted 覆盖条数口径失效需清空 */
  const withMessagesChanged = (c: Conversation, messages: ChatMessage[]): Conversation => {
    return { ...c, messages, compacted: undefined };
  };

  const patchMsg = (convId: string, msgId: string, patch: Partial<ChatMessage>) => {
    opts.setChat((s) => {
      /* 流式播放期间每帧都会调用这里:用下标定位 + slice 原地替换目标项,
       * 避免每次 map 生成全部消息/对话的闭包与临时对象;未命中直接返回原状态。 */
      const ci = s.conversations.findIndex((c) => c.id === convId);
      if (ci < 0) return s;
      const c = s.conversations[ci];
      const mi = c.messages.findIndex((m) => m.id === msgId);
      if (mi < 0) return s;
      const messages = c.messages.slice();
      messages[mi] = { ...messages[mi], ...patch };
      const conversations = s.conversations.slice();
      conversations[ci] = { ...c, messages };
      return { ...s, conversations };
    });
  };

  /** 会话级累计用量累加(每次请求结束;基于最新 state 计算,避免闭包陈旧) */
  const accumulateUsage = (convId: string, u: WailsUsage, independent = false) => {
    opts.setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id !== convId
          ? c
          : {
              ...c,
              usage: {
                inputTokens: (c.usage?.inputTokens || 0) + (u.promptTokens || 0),
                lastInputTokens: (independent ? c.usage?.lastInputTokens : u.promptTokens) || 0,
                cacheHitTokens: (c.usage?.cacheHitTokens || 0) + (u.cacheHitTokens || 0),
                outputTokens: (c.usage?.outputTokens || 0) + (u.completionTokens || 0),
                thinkingTokens: (c.usage?.thinkingTokens || 0) + (u.reasoningTokens || 0),
              },
            }
      ),
    }));
  };

  /** 消息转模型对话记录(段模型优先:只取正文 text 段,思考/工具不发给模型) */
  const toWailsMsg = (m: ChatMessage): WailsChatMessage => ({
    role: (m.role === 'user' ? 'user' : 'assistant') as 'user' | 'assistant',
    content: messageText(m),
    // 历史只回传路径,图片也按文件处理。
    ...(m.role === 'user' && (m.files?.length || m.images?.length)
      ? { files: [...(m.files || []).map(({ path, isDir }) => ({ path, isDir })), ...(m.images || []).map(({ path }) => ({ path }))] }
      : {}),
  });

  /** 兜底条数:数据异常找不到用户提问时,原样发送最近这么多条消息 */
  const HISTORY_RECENT_KEEP = 6;

  /** 原样发送的起点:最后一条用户提问及其之后的全部消息。
   *
   *  上一轮回复里的过程旁白对「接着往下干」有用(模型能看到最后做了哪些步骤、
   *  结论是怎么来的),所以整条回复原样保留、不做结论裁剪;更早的回复才只留结论。 */
  const recentKeepFrom = (msgs: ChatMessage[]): number => {
    for (let i = msgs.length - 1; i >= 0; i--) if (msgs[i].role === 'user') return i;
    return Math.max(0, msgs.length - HISTORY_RECENT_KEEP);
  };

  /** 旧气泡 → 模型消息:丢过程、留结论(用户消息原样;规则见 utils/historyCondense) */
  const toCondensedMsg = (m: ChatMessage): WailsChatMessage =>
    m.role === 'user' ? toWailsMsg(m) : { role: 'assistant', content: condenseConclusion(m) };

  /** 构建发送给模型的上下文:只取非空消息(inContext === false 仅作旧数据兼容,
   *  新的手动上下文管理已移除,不再产生该字段)。
   *  空消息(如被中断的流式占位)与 Go 端 buildAgentMessages 的跳过逻辑保持一致,
   *  否则 compacted.count 的「过滤后条数」口径会错位。
   *  内容层面:上一轮(最后一条用户提问起)原样,更早的 AI 气泡只留结论
   *  (见 utils/historyCondense 的 condenseConclusion)。过滤与条数口径不变,只改 content。 */
  const toHistory = (msgs: ChatMessage[]): WailsChatMessage[] => {
    const kept = msgs.filter((m) => m.inContext !== false && Boolean(messageText(m) || (m.role === 'user' && (m.files?.length || m.images?.length))));
    const keepFrom = recentKeepFrom(kept);
    return kept.map((m, i) => (i >= keepFrom ? toWailsMsg(m) : toCondensedMsg(m)));
  };

  /** 把一条被中断的 AI 气泡里「已完成的工具轮次」物化成模型消息(「继续」续跑用)。
   *
   *  AI 气泡可以包含几十上百轮工具调用,中断只发生在最后一轮请求(模型调用失败/
   *  用户停止),此前各轮的工具调用早已执行完毕、结果确定。继续时应把这些往返原样
   *  交给模型,只重发最后一轮请求,而不是把整个气泡丢掉重来。
   *
   *  只携带「工具真正执行完」的轮次(status = done/error/denied,即模型已拿到结果);
   *  running/interrupted 的轮次与失败那一轮的半截正文一律丢弃——那正是要重新生成的部分。
   *  工具结果取气泡里保存的文本(result / error;超长结果当时已落盘为预览)。 */
  const resumeHistory = (m: ChatMessage): WailsChatMessage[] => {
    const groups = new Map<number, { texts: string[]; tools: Extract<Seg, { type: 'tool' }>[] }>();
    for (const s of m.segments || []) {
      if (s.type === 'think') continue;
      const r = s.round ?? 0;
      const g = groups.get(r) || { texts: [], tools: [] };
      if (s.type === 'text') g.texts.push(s.text);
      // 虚拟工具段(压缩上下文的过程卡片)不是模型发起的调用,物化成 tool_calls
      // 会把不存在的工具名发给模型(上游直接报错),一律跳过
      else if (!s.virtual && (s.status === 'done' || s.status === 'error' || s.status === 'denied')) g.tools.push(s);
      groups.set(r, g);
    }
    const out: WailsChatMessage[] = [];
    for (const r of [...groups.keys()].sort((a, b) => a - b)) {
      const g = groups.get(r)!;
      if (!g.tools.length) continue; // 没有已完成的工具调用 → 该轮不携带
      /* 调用 id 用「段 id + 轮次」:同一气泡多次续写时段的 callId(stream-<round>-<idx>)
       * 会重复出现,直接沿用会造出重复的 tool_call_id(tool_calls 与 tool 消息靠它配对) */
      const ids = g.tools.map((t) => `${t.id}#r${r}`);
      out.push({
        role: 'assistant',
        content: g.texts.join('\n\n').trim(),
        toolCalls: g.tools.map((t, i) => ({
          id: ids[i],
          type: 'function',
          function: { name: t.tool, arguments: t.args && t.args.trim() ? t.args : '{}' },
        })),
      });
      g.tools.forEach((t, i) => {
        out.push({
          role: 'tool',
          toolCallId: ids[i],
          content: t.status === 'done' ? t.result || '(空结果)' : t.error || '工具执行失败',
        });
      });
    }
    return out;
  };

  return {
    conversations,
    active,
    selectConv,
    ensureConvWorkspace,
    makeConv,
    newConv,
    newConvInWorkspace,
    pendingDelete,
    deleteConv,
    doDeleteConv,
    confirmDeleteConv,
    patchConv,
    renameConv,
    togglePinConv,
    openFolder,
    withMessagesChanged,
    patchMsg,
    accumulateUsage,
    toWailsMsg,
    toHistory,
    resumeHistory,
  };
}
