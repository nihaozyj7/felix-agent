import { computed, ref, type ShallowRef } from 'vue';
import type { ChatState } from './useChatStore';
import type { ChatMessage, Conversation, Seg } from '../types';
import type { WailsChatMessage, WailsUsage, WailsWorkspaceDeleteImpact } from '../wails.d';
import { segmentsToText } from '../streamModel';
import { blocksToText } from '../utils/markdown';
import { nowTime, uid } from '../utils/ids';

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

  const selectConv = (id: string) => opts.setChat((s) => ({ ...s, activeId: id }));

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

  /** 在指定对话所在的工作区新建对话:复用该工作区的文件夹,但创建全新空对话。
   *  srcConvId 缺省(或不是字符串,如按钮事件对象)时用当前激活对话;
   *  历史栏分组模式的「项目组 +」按钮会传入组内任一对话 id。 */
  const newConvInWorkspace = (srcConvId?: string) => {
    const cur =
      (typeof srcConvId === 'string' ? conversations.value.find((c) => c.id === srcConvId) : null) || active.value;
    const id = uid();
    const conv = makeConv(id, { workspace: cur?.workspace || '' });
    opts.setChat((s) => ({ conversations: [conv, ...s.conversations], activeId: id }));
    const go = window.go;
    if (cur?.id && go?.main?.App?.ReuseWorkspace) {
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
    opts.onNotify(cur?.id ? '已在当前工作区新建对话' : '已新建对话');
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
    opts.setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id === convId
          ? { ...c, messages: c.messages.map((m) => (m.id === msgId ? { ...m, ...patch } : m)) }
          : c
      ),
    }));
  };

  /** 会话级累计用量累加(每次请求结束;基于最新 state 计算,避免闭包陈旧) */
  const accumulateUsage = (convId: string, u: WailsUsage) => {
    opts.setChat((s) => ({
      ...s,
      conversations: s.conversations.map((c) =>
        c.id !== convId
          ? c
          : {
              ...c,
              usage: {
                inputTokens: (c.usage?.inputTokens || 0) + (u.promptTokens || 0),
                lastInputTokens: u.promptTokens || 0,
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
    content:
      m.role === 'user'
        ? m.text || ''
        : segmentsToText(m.segments) || blocksToText(m.blocks || []) || m.text || '',
  });

  /** 最近多少条消息(约两三个问答)的过程正文原样发送给模型 */
  const HISTORY_RECENT_KEEP = 6;
  /** 旧气泡结论正文的保留上限(字符);超出按「首部 70% + 尾部 30%」截断 */
  const HISTORY_CONCLUSION_MAX = 4000;

  /** 单个 AI 气泡送给模型的历史正文(只保留结论)。
   *
   *  一个气泡里可能有几十段正文——「我先读一遍现有文档」「现在用脚本逐处改写」
   *  「替换已全部完成」这类阶段性旁白是当时的工作过程,对下一次对话没有价值;
   *  留在上下文里反而会让模型继续模仿「叙述代替执行」的模式(把该调工具的
   *  动作写进正文,一个工具都不调)。这里只取最后一段(工作完成后的结论/概要);
   *  末段极短时连同前一段一起保留,避免丢掉真结论。 */
  const conclusionText = (m: ChatMessage): string => {
    const texts = (m.segments || [])
      .filter((s): s is Extract<Seg, { type: 'text' }> => s.type === 'text' && Boolean(s.text.trim()))
      .map((s) => s.text);
    let out: string;
    if (texts.length > 1) {
      out = texts[texts.length - 1];
      if (out.length < 80) out = texts[texts.length - 2] + '\n\n' + out;
    } else if (texts.length === 1) {
      out = texts[0];
    } else {
      out = blocksToText(m.blocks || []) || m.text || '';
    }
    const chars = [...out];
    if (chars.length <= HISTORY_CONCLUSION_MAX) return out;
    const head = Math.floor(HISTORY_CONCLUSION_MAX * 0.7);
    const tail = HISTORY_CONCLUSION_MAX - head;
    return (
      chars.slice(0, head).join('') +
      `\n\n…(此处省略 ${chars.length - head - tail} 字)…\n\n` +
      chars.slice(chars.length - tail).join('')
    );
  };

  /** 旧气泡 → 模型消息:丢过程、留结论(用户消息原样) */
  const toCondensedMsg = (m: ChatMessage): WailsChatMessage =>
    m.role === 'user' ? toWailsMsg(m) : { role: 'assistant', content: conclusionText(m) };

  /** 构建发送给模型的上下文:只取非空消息(inContext === false 仅作旧数据兼容,
   *  新的手动上下文管理已移除,不再产生该字段)。
   *  空消息(如被中断的流式占位)与 Go 端 buildAgentMessages 的跳过逻辑保持一致,
   *  否则 compacted.count 的「过滤后条数」口径会错位。
   *  内容层面:最近 HISTORY_RECENT_KEEP 条原样,更早的 AI 气泡只留结论
   *  (见 conclusionText)。过滤与条数口径不变,只改 content。 */
  const toHistory = (msgs: ChatMessage[]): WailsChatMessage[] => {
    const kept = msgs.filter(
      (m) => m.inContext !== false && Boolean(segmentsToText(m.segments) || m.text || (m.blocks && m.blocks.length))
    );
    const keepFrom = Math.max(0, kept.length - HISTORY_RECENT_KEEP);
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
      else if (s.status === 'done' || s.status === 'error' || s.status === 'denied') g.tools.push(s);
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
