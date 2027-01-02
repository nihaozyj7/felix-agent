import { computed, nextTick, ref, type Ref } from 'vue';
import type {
  ChatMessage,
  CompactRunState,
  Conversation,
  GuideNote,
  PickedFile,
  PickedImage,
  QueuedSend,
  ReplyStats,
  Settings,
} from '../types';
import { normalizeThinking } from '../types';
import type { ChatState } from './useChatStore';
import { createStreamPlayer } from './useStreamPlayer';
import { COMPACT_TOOL } from '../streamModel';
import { buildAiPlaceholder, buildStreamPayload, buildUserMessage, messageAttachments } from '../utils/streamPayload';
import { avgSpeed, SPEED_FALLBACK } from '../utils/speed';
import { playDoneSound } from '../utils/notification';
import { outputLimitFor, resolveContextLimit } from '../utils/context';
import { replyElapsedMs } from '../utils/duration';
import { messagesForDisk } from '../utils/diskMessages';
import { sameHistoryPrefix } from '../utils/historyCompaction';
import { nowTime, short, uid } from '../utils/ids';
import { perfMark } from '../utils/perfProbe';
import type { WailsChatMessage, WailsStreamEvent, WailsUsage } from '../wails.d';

/**
 * 流式请求生命周期(从 App.vue 抽出):
 *
 * 一次回复从 sendPrompt 发起(占位气泡 → StartStream → 订阅 chat:stream),
 * 事件按顺序喂给播放器(composables/useStreamPlayer)并把用量/预算/压缩进度等
 * 会话级状态回写;done / error / 用户停止三条收尾路径都在这里闭合。
 *
 * 并发支持:多个对话可以同时流式,所以下面所有瞬态状态都按 convId 存
 * (streamStops / streamGuides / streamingConvIds / tokRates / liveTokRates / ctxBudgets),
 * 一个对话的收尾不会动到别的对话。
 *
 * 与 App 的分工:
 *   - 对话数据、补丁(setChat/patchConv/patchMsg)、设置、队列(flushQueue/keepGuides)、
 *     提示条(toastMsg)由 App 注入;
 *   - 工具授权确认 / ask_user 表单 / 循环检测这三类交互事件的界面状态在 App,
 *     经 onAskEvent 交还(它们不改流式生命周期);
 *   - App 只保留 sendPrompt(发起)与 stopConvStream(停止)两个入口调用。
 */

export interface SendPromptOptions {
  appendUser: boolean;
  history: WailsChatMessage[];
  isFirst: boolean;
  /** 早期对话已压缩为摘要(A1):Go 端直接复用,避免重复压缩 */
  compacted?: { summary: string; count: number };
  /** 随本次请求一起发送的图片(排队发送时来自入队时的快照) */
  images?: PickedImage[];
  /** 随本次请求一起发送的文件与文件夹(同上) */
  files?: PickedFile[];
  /** 续写已有气泡(「继续」):复用这条被中断的回复,已完成的段原样保留,
   *  新内容追加在其后,不新建气泡 */
  resumeMsgId?: string;
  loopOriginal?: string;
}

export interface UseStreamRequestOptions {
  chat: Ref<ChatState>;
  setChat: (updater: ChatState | ((prev: ChatState) => ChatState)) => void;
  settings: Ref<Settings>;
  /** 目标对话自己的模型(不是激活对话的模型;排队出队、后台对话的重发都要用它) */
  modelForConv: (convId: string) => string;
  /** modelForConv 取不到时的兜底(激活对话的模型) */
  currentModel: () => string;
  patchConv: (id: string, patch: Partial<Conversation>) => void;
  patchMsg: (convId: string, msgId: string, patch: Partial<ChatMessage>) => void;
  accumulateUsage: (convId: string, u: WailsUsage, independent?: boolean) => void;
  /** 立即落盘(出错/停止/循环模式起步时用,不等 debounce) */
  flushNow: (opts?: { force?: boolean }) => Promise<void>;
  toastMsg: (msg: string) => void;
  /** 压缩运行态(按对话;状态栏与上下文面板共用,状态本身仍在 App) */
  patchCompactRun: (convId: string, patch: Partial<CompactRunState>) => void;
  /** 读该对话当前的压缩运行态(事件只带增量,阶段/耗时等要接着上一条补) */
  compactRunOf: (convId: string) => CompactRunState | undefined;
  /** 让消息列表把这条 AI 气泡对齐到视口顶部 */
  requestAlign: (msgId: string) => void;
  /** 清掉该对话的待确认工具调用与表单(停止/异常结束时) */
  clearConvAsks: (convId: string) => void;
  /** 撤掉某个 callId 的 ask_user 表单(结果已回传) */
  dropFormAskByCallId: (callId: string) => void;
  /** 工具授权确认 / ask_user 表单 / 循环检测事件(界面状态与提示音在 App) */
  onAskEvent: (ev: WailsStreamEvent, convId: string) => void;
  /** 本轮结束后自动发出队首的排队消息 */
  flushQueue: (convId: string) => void;
  /** 引导没赶上本轮:保留原文与附件,需手动发送 */
  keepGuides: (convId: string, items: QueuedSend[]) => void;
}

/** 提示条标题行:错误原文的第一句,过长截断(详情里保留全文) */
const interruptHeadline = (err?: string): string => {
  const line =
    (err || '').split('\n').map((s) => s.trim()).find(Boolean) || '模型调用失败';
  return short(line, 160);
};

/** 提示条详情:错误原文 + 请求上下文(模型 / 请求 id / 时间),「查看详情」展开时显示 */
const interruptDetail = (err: string | undefined, modelName: string, requestId: string): string =>
  [
    err || '未知错误',
    '',
    `模型:${modelName}`,
    `请求 id:${requestId}`,
    `时间:${new Date().toLocaleString()}`,
  ].join('\n');

export function useStreamRequest(opts: UseStreamRequestOptions) {
  const {
    chat, setChat, settings, patchConv, patchMsg, accumulateUsage, flushNow, toastMsg,
    patchCompactRun, compactRunOf, requestAlign, clearConvAsks, dropFormAskByCallId, onAskEvent,
    flushQueue, keepGuides, modelForConv, currentModel,
  } = opts;

  /* 当前流式回复的渲染播放速率(字符/秒):发送前取该模型最近 3 条回复的平均输出速度 */
  const streamRate = ref(SPEED_FALLBACK);
  /* 流式速率读数按**对话**隔离(convId → 读数),不共用一个 ref:
   * 不同对话可以同时流式(见下面的 streamStops 并发支持),而播放器是往一个共享 ref 里写
   * 读数的 —— 两个对话同时跑时后写的那条会把前一条的读数整段覆盖,两个气泡看起来速度
   * 一模一样。每个对话各有自己的槽位,由 rateRefFor() 包成播放器要的 Ref<number>。
   *   tokRates     = 状态行「最近一分钟窗口速率」(token/秒)
   *   liveTokRates = 气泡右下角「当前速度」(本次请求累计平均;0 = 还没测到过) */
  const tokRates = ref<Record<string, number>>({});
  const liveTokRates = ref<Record<string, number>>({});
  /** 上下文预算口径(Go 引擎每轮下发;状态栏据此画与后端一致的阈值刻度)。按对话存:
   *  并发对话每一轮都会下发,只存一个值会被后到的那条盖掉。 */
  const ctxBudgets = ref<Record<string, any>>({});

  /** 把「按对话存的速率表」包成播放器接口要的 Ref<number>:读写只落到该对话自己的槽位 */
  const rateRefFor = (map: Ref<Record<string, number>>, convId: string) =>
    computed<number>({
      get: () => map.value[convId] ?? 0,
      set: (v: number) => {
        map.value = { ...map.value, [convId]: v };
      },
    });

  /* 各对话进行中的流式请求停止句柄(convId → stop)。并发支持:不同对话可同时流式,
   * 互不干扰;同一对话同一时刻只保留一个(新请求会先停旧的)。非响应式,仅在停止时读取。 */
  const streamStops = new Map<string, () => void>();
  /* 各对话进行中的引导投递入口(convId → 把排队项作为引导投给当前请求) */
  const streamGuides = new Map<string, (item: QueuedSend) => void>();
  /* 正在接收流式的对话 id 集合(响应式;done/error/stop 时移除)。
   * 与消息的 streaming 字段(接收+播放)不同,这里只表达「接收中」,
   * 与原 streamingActive 语义一致,供停止按钮/输入区按对话切换。 */
  const streamingConvIds = ref<Set<string>>(new Set());

  /** 各对话的「任务已完成、但你还没看」标记(历史栏据此显示完成标识;切到该对话即清除)。
   * 只放内存:重启后旧对话没必要再提醒「刚做完」。
   * 状态优先级见 SidebarConvItem:等待你操作 > 正在生成 > 已完成。 */
  const doneConvIds = ref<Set<string>>(new Set());

  /** 标记某对话任务已完成(当前正在看的对话不标记:用户就在里面,气泡已经看得到) */
  const markConvDone = (convId: string) => {
    if (!convId || convId === chat.value.activeId) return;
    const next = new Set(doneConvIds.value);
    next.add(convId);
    doneConvIds.value = next;
  };

  /** 清除完成标识(用户切到该对话 / 该对话异常结束) */
  const clearConvDone = (convId: string) => {
    if (!convId || !doneConvIds.value.has(convId)) return;
    const next = new Set(doneConvIds.value);
    next.delete(convId);
    doneConvIds.value = next;
  };

  /** 停止指定对话的进行中流式(仅该对话;doStop 内部会从 streamStops 移除并收尾)。
   * 并发支持的关键:跨对话的流式不受影响。 */
  const stopConvStream = (convId: string) => {
    streamStops.get(convId)?.();
  };

  /** 更新「正在接收流式」的对话集合(响应式替换,保证 computed 触发) */
  const markConvStreaming = (convId: string, on: boolean) => {
    const next = new Set(streamingConvIds.value);
    if (on) next.add(convId);
    else next.delete(convId);
    streamingConvIds.value = next;
  };

  /** 把一条排队项作为「引导」投给该对话进行中的请求;该对话没有流式在跑时返回 false */
  const sendGuide = (convId: string, item: QueuedSend): boolean => {
    const inject = streamGuides.get(convId);
    if (!inject) return false;
    inject(item);
    return true;
  };

  /* ---------- 流式请求核心:向指定会话发起一次回复(可省略追加用户消息) ---------- */
  const sendPrompt = (
    convId: string,
    prompt: string,
    opts: SendPromptOptions
  ) => {
    const { appendUser, history, isFirst, compacted, images, files, resumeMsgId } = opts;
    /* 归因打点:一轮回复从这里起步,卡顿发生时能对上「是发送导致的」 */
    perfMark('send');
    /* A1 摘要覆盖条数的累计值:一轮请求可能触发多次压缩(每轮工具循环前检查),事件回写必须基于累计值 */
    let compactedCount = compacted?.count || 0;
    /* 读当前气泡:中断定格耗时要用它最近一次写回的累计值 */
    const msgOf = (id: string): ChatMessage | undefined =>
      chat.value.conversations.find((c) => c.id === convId)?.messages.find((m) => m.id === id);

    const go = window.go;
    if (!go?.main?.App?.StartStream) {
      toastMsg('当前为浏览器预览模式,请运行 wails dev 使用真实模型');
      return;
    }
    /* 最后活动时刻(历史栏分组按它倒序):发一轮消息就刷新,不必等 done */
    // 继续会改写原气泡。若摘要已覆盖到该气泡,本次不能复用,后续也不能再用。
    patchConv(convId, { updatedAt: Date.now(), ...(resumeMsgId && !compacted ? { compacted: undefined } : {}) });
    /* 当前对话的思考强度:对话未手动设置过时跟随「新对话默认思考强度」 */
    const convTh = normalizeThinking(chat.value.conversations.find((c) => c.id === convId)?.thinking);
    const thinking = convTh ?? settings.value.defaultThinking;

    if (appendUser) {
      /* 附件只留路径与文件名(缩略图渲染时再按 path 取),构造见 utils/streamPayload */
      const userMsg = buildUserMessage({ id: uid(), time: nowTime(), prompt, images, files });
      setChat((s) => ({
        ...s,
        conversations: s.conversations.map((c) =>
          c.id === convId
            ? {
                ...c,
                messages: [...c.messages, userMsg],
                /* 只有首条消息才写「文本截断」占位标题/摘要:
                 * 后续消息若继续写,会把标题模型生成的标题覆盖回该条消息的截断文本
                 * (表现为「标题模型调用了,标题却总是截断」)。
                 * 用户手动重命名过 → 标题保持用户的名字。 */
                ...(isFirst && !c.titleEdited ? { title: short(prompt, 16) } : {}),
                ...(isFirst ? { summary: short(prompt, 18) } : {}),
              }
            : c
        ),
      }));
    }

    /* 占位 AI 消息(流式回填);「继续」时复用被中断的那条气泡,不新建 */
    const resumeMsg = resumeMsgId
      ? chat.value.conversations.find((c) => c.id === convId)?.messages.find((m) => m.id === resumeMsgId)
      : undefined;
    const aiMsgId = resumeMsgId || uid();
    if (resumeMsgId && resumeMsg) {
      /* 续写:已完成的段原样保留,只清掉中断提示与上一轮的收尾标志;
       * elapsedMs(之前几段已定格的累计耗时)保持不动,只把 startedAt 重置为本次请求的开始,
       * 气泡右下角的耗时便在原来的基础上继续累加 */
      patchMsg(convId, resumeMsgId, {
        interrupt: undefined,
        streaming: true,
        playFast: false,
        thinkDone: false,
        startedAt: Date.now(),
        view: undefined,
      });
    } else {
      setChat((s) => ({
        ...s,
        conversations: s.conversations.map((c) =>
          c.id === convId
            ? {
                ...c,
                messages: [
                  ...c.messages,
                  buildAiPlaceholder(aiMsgId, nowTime(), Date.now()),
                ],
              }
            : c
        ),
      }));
    }

    /* 显式告知消息列表:把这条 AI 气泡对齐到视口顶部(回复自上而下生长) */
    requestAlign(aiMsgId);
    const requestConv = chat.value.conversations.find(c => c.id === convId);
    if (requestConv?.loopMode) void flushNow({ force: true });

    const requestId = uid();
    /* 本次请求使用的模型 = **目标对话自己的**模型,不是当前激活对话的:
     * 排队消息出队、后台对话的「继续/重新生成」都会在另一个对话正被看着时走到这里,
     * 用激活对话的模型会把模型发给目标对话(模型串线)。
     * 顺带记一份:播放期间(可能跨几十秒)切换模型时,速度样本仍记到发起请求的模型上。 */
    const reqModel = modelForConv(convId) || currentModel();
    /* 渲染播放速率:初始取该模型最近 3 条回复的平均输出速度(字符/秒),仅作
     * 首个实时样本到达前的兜底;流开始后由 liveRate 实时测量接管。 */
    const playRate = avgSpeed(reqModel);
    streamRate.value = playRate;

    /* 渲染播放器:数据层(段模型)与播放层(分批揭示)都在 composables/useStreamPlayer 内,
     * 这里只负责发起请求、分派事件与收尾回调 */
    const player = createStreamPlayer({
      msgId: aiMsgId,
      model: reqModel,
      initialRate: playRate,
      /* 平滑流式输出(设置里可关):关掉回到按批揭示的旧节奏 */
      smooth: settings.value.smoothStream !== false,
      tokRate: rateRefFor(tokRates, convId),
      liveTokRate: rateRefFor(liveTokRates, convId),
      patch: (p: Partial<ChatMessage>) => patchMsg(convId, aiMsgId, p),
      onFinished: (s) => finishDone(s),
      onIdle: () => flushQueue(convId),
      clearStopHandle: () => streamStops.delete(convId),
      /* 续写已有气泡:保留旧段,新事件的轮次整体后移(不得与旧段混进同一渲染块);
       * 旧正文段的播放游标在播放器内预置为全文长度,不会重播。 */
      initialSegments: resumeMsg?.segments,
      roundOffset: resumeMsg?.segments?.length
        ? resumeMsg.segments.reduce((mx, s) => Math.max(mx, s.round ?? 0), 0) + 1
        : 0,
    });

    /* 首条消息 → 用标题模型生成标题与摘要(覆盖发送时的文本截断)。
     * 在 done 事件里立即发起,不依赖气泡播放完成:窗口最小化/切后台时
     * requestAnimationFrame 会被暂停,播放回调迟迟不触发,标题就会一直停在截断。 */
    const generateMeta = () => {
      if (!isFirst) return;
      if (!settings.value.titleModel) {
        console.warn('[meta] 未配置标题生成模型,标题保持文本截断');
        return;
      }
      go.main.App.GenerateMeta(prompt)
        .then((res) => {
          if (res.error) {
            console.warn('[meta] 标题生成失败:', res.error);
            toastMsg(`标题生成失败:${res.error}`);
            return;
          }
          if (res.title || res.summary) {
            /* 用户已手动重命名过 → 标题保持用户的名字,只回填摘要 */
            const convNow = chat.value.conversations.find((c) => c.id === convId);
            patchConv(convId, {
              ...(res.title && !convNow?.titleEdited ? { title: res.title } : {}),
              ...(res.summary ? { summary: res.summary } : {}),
            });
          }
        })
        .catch((e) => {
          console.warn('[meta] 标题生成异常:', e);
          toastMsg('标题生成失败:调用出错');
        });
    };

    /* 已提示过「关闭自动版本快照」的对话(见 git_scale.go 的规模熔断):只提示一次 */
    const scaleWarned = new Set<string>();

    /* 流式结束收尾:耗时落定 + 自动 git 提交(对话快照 + 工作区改动) */
    const finishDone = (reqStats?: ReplyStats) => {
      /* 用量已在每轮 usage 事件实时累加,此处不再累加(done 的 usage 为全部轮次
       * 累计,重复累加会 double-count);仅把 stats 附到消息上。 */
      /* 耗时落定:本气泡累计(此前被中断的几段 + 本次请求时长),并清掉 startedAt。
       * 中断过又「继续」的气泡,右下角显示的是各段之和,而不是只算最后一次请求。 */
      patchMsg(convId, aiMsgId, {
        elapsedMs: (msgOf(aiMsgId)?.elapsedMs ?? 0) + (reqStats?.totalMs ?? 0),
        startedAt: undefined,
      });

      /* 对话完成 → 自动 git 提交(对话快照 + 工作区文件改动)。
       * 延后一拍读取最新 conversations(含刚回填的回复)。 */
      if (go.main.App.CommitWorkspace) {
        window.setTimeout(() => {
          const convNow = chat.value.conversations.find((c) => c.id === convId);
          if (!convNow) return;
          /* 版本快照也是落盘:同样剥掉播放视图 view(与 SaveConversation 共用 useChatStore 的同一口径),
           * 否则流式期间收尾提交会把截断副本写进 git 快照 */
          go.main.App.CommitWorkspace(convId, convNow.title, convNow.summary, messagesForDisk(convNow.messages))
            .then((res) => {
              /* 把本次提交(无改动时是当前 HEAD)记到这条回复上:
               * 气泡「回退到此回复」据此把工作区代码回到这条回复产生时的状态 */
              if (res.hash) patchMsg(convId, aiMsgId, { headCommit: res.hash });
              if (res.committed) toastMsg(`已提交版本 ${res.hash.slice(0, 7)}`);
              /* 工作区规模超出内置版本管理上限时后端会整体熔断该对话的自动快照,
               * 这里只提示一次,不打扰后续每一轮 */
              if (res.message && res.message.includes('自动版本快照') && !scaleWarned.has(convId)) {
                scaleWarned.add(convId);
                toastMsg(res.message);
              }
            })
            .catch(() => undefined);
        }, 120);
      }
    };

    /* 每轮独立登记，先于 IPC 建立；消费事件和 IPC 返回可按任意顺序到达。
     * 只有本轮未确认的条目能退回，正文相同、带附件或只有附件都按投递 id 区分。 */
    const pending = new Map<string, QueuedSend>();
    const showGuide = (item: QueuedSend, injected: string) => {
      const msg = msgOf(aiMsgId);
      if (!msg || msg.guides?.some(g => g.id === item.id)) return;
      const attachCount = item.images.length + item.files.length;
      const note: GuideNote = {
        id: item.id, text: item.text, key: injected, time: nowTime(), ts: Date.now(),
        ...(attachCount ? { attachCount, ...messageAttachments(item) } : {}),
      };
      patchMsg(convId, aiMsgId, { guides: [...(msg.guides || []), note] });
    };
    const restoreGuides = (items: QueuedSend[]) => {
      if (!items.length) return;
      const ids = new Set(items.map(item => item.id));
      for (const id of ids) pending.delete(id);
      const guides = msgOf(aiMsgId)?.guides;
      if (guides) patchMsg(convId, aiMsgId, { guides: guides.filter(g => !g.id || !ids.has(g.id)) });
      keepGuides(convId, items);
    };
    const injectGuide = async (item: QueuedSend) => {
      pending.set(item.id, item);
      let injected = '';
      try {
        injected = await go.main.App.InjectGuidance(
          convId, requestId, item.id, item.text,
          item.images.map(({ path, name }) => ({ path, name })),
          item.files.map(({ path, name, isDir }) => ({ path, name, isDir: !!isDir }))
        );
      } catch { /* 投递失败也只保留原消息，不打断回复 */ }
      if (!pending.has(item.id)) return;
      if (!injected) return restoreGuides([item]);
      showGuide(item, injected);
      toastMsg('引导已投递，模型下一次请求时生效');
    };
    const finishGuides = () => {
      if (streamGuides.get(convId) === injectGuide) streamGuides.delete(convId);
      restoreGuides([...pending.values()]);
    };

    const unsub = window.runtime?.EventsOn('chat:stream', (ev: WailsStreamEvent) => {
      if (player.isFinished() || ev.requestId !== requestId) return;
      /* 实时速率采样:增量按实际到达统计(不放在 feed 内,
       * 避免乱序重放时对同一 delta 重复计数);播放节奏只跟正文增量走 */
      if ((ev.kind === 'think_delta' || ev.kind === 'text_delta') && ev.delta) {
        player.sampleRate(ev.delta, ev.kind === 'text_delta');
      }
      if (ev.kind === 'arg_delta' && ev.chars) player.sampleArgDelta(ev.chars);
      switch (ev.kind) {
        /* 压缩上下文的过程卡片(虚拟工具,不是模型发起的调用):同一份状态喂给
         * 状态栏与面板(compactRuns),同时照常进段模型在气泡里渲染成一张卡片。
         * 关掉面板/切走对话都不影响它 —— 这正是之前「压缩黑箱」的根因。 */
        case 'tool_begin':
          if (ev.tool === COMPACT_TOOL) {
            patchCompactRun(convId, {
              source: 'auto',
              phase: 'prepare',
              text: '正在准备压缩…',
              done: 0,
              total: 0,
              startedAt: Date.now(),
              finished: false,
              canceled: false,
              error: '',
              result: '',
              logs: [],
            });
          }
          player.feed(ev);
          break;
        case 'tool_progress':
          if (ev.tool === COMPACT_TOOL) {
            const prev = compactRunOf(convId);
            /* 自动压缩没有独立 topic:它的过程日志也走这条事件(compactLog=true),
             * 追加进同一份 logs —— 面板里两种压缩看到的是同一种「过程列表」 */
            patchCompactRun(convId, {
              phase: ev.compactPhase || prev?.phase || '',
              text: ev.compactLog ? prev?.text || '' : ev.result || prev?.text || '',
              done: ev.compactDone ?? prev?.done ?? 0,
              total: ev.compactTotal || prev?.total || 0,
              ...(ev.compactLog && ev.result
                ? { logs: [...(prev?.logs || []), { at: Date.now(), text: ev.result }].slice(-400) }
                : {}),
            });
          }
          player.feed(ev);
          break;
        case 'tool_result':
          if (ev.tool === COMPACT_TOOL) {
            const prev = compactRunOf(convId);
            const startedAt = prev?.startedAt ?? Date.now();
            patchCompactRun(convId, {
              phase: 'finish',
              text: ev.result || prev?.text || '',
              finished: true,
              canceled: (ev.error || '').includes('取消'),
              error: ev.error || '',
              result: ev.error || ev.result || '',
              durationMs: Math.max(0, Date.now() - startedAt),
            });
          }
          if (ev.callId) dropFormAskByCallId(ev.callId);
          player.feed(ev);
          break;
        case 'think_begin':
        case 'think_delta':
        case 'think_end':
        case 'text_begin':
        case 'text_delta':
        case 'text_end':
          /* ask_user 的结果已回传(提交 / 取消 / 后端超时跳过)→ 立刻撤掉表单面板:
           * Go 端已经不再等待这个 callId,面板留着就是点不动的僵尸表单(点了提交也没人接)。
           * 其余工具没有待填表单,dropFormAskByCallId 是空操作。 */
          if (ev.callId) dropFormAskByCallId(ev.callId);
          player.feed(ev);
          break;
        case 'usage':
          if (ev.tool === 'loop_verify') {
            if (ev.usage) accumulateUsage(convId, ev.usage, true);
            break;
          }
          /* 每轮工具调用结束,模型返回具体用量 → 实时累加会话统计。
           * 状态栏的上下文占用(lastInputTokens)与总 token 数随之即时刷新,
           * 不必等整个 agent 循环结束。
           * 同时把「本次请求速度」定稿冻结:这一轮请求结束了,气泡右下角继续显示这一轮的
           * 读数(用户要求不退回占位「~」),下一轮请求(工具执行完再发起)从自己的首字重新计时。
           * 定稿用本轮真实 completionTokens 当分子(比估算准),分母是前端测的「首字到现在」。 */
          if (ev.usage) accumulateUsage(convId, ev.usage);
          player.endRequest(ev.usage?.completionTokens);
          break;
        case 'done': {
          finishGuides();
          unsub?.();
          /* 停止句柄保留到播放结束(fastFinish 才移除):
           * done 后气泡还在逐批播放,此时用户「立即发送」排队消息或点停止,
           * 仍需能把这条消息瞬间收尾,否则它会永远停在 streaming 态。 */
          markConvStreaming(convId, false);
          /* 任务正常结束 → 历史栏标记「任务已完成」(切到该对话即清除) */
          markConvDone(convId);
          /* 侧栏时间从「首次创建时刻」改为「本轮完成时刻」:done 即 agent 正常收尾,
           * 把当前 HH:MM 写回对话,随 UI 状态索引持久化。用户主动停止 / 异常中断
           * 不走这条分支(它们不写 time),因此那两种结束不会冒充「完成」。 */
          patchConv(convId, { time: nowTime(), updatedAt: Date.now() });
          /* done 事件闭合所有打开的段;数据已全,剩余内容由播放器播完
           * (严格段序不跳过),播放完成回调 player 内部统一收尾。
           * 注意:不能走 feed(它会 patch streaming:false 造成一帧全显闪烁)。 */
          player.markDone(ev);
          /* 首条消息 → 标题/摘要生成(用标题模型,不等播放动画结束) */
          generateMeta();
          /* 任务完成提示音(开关开启时) */
          if (settings.value.notifySound) playDoneSound(settings.value.notifySoundStyle, settings.value.notifyVolume);
          break;
        }
        case 'error': {
          finishGuides();
          unsub?.();
          streamStops.delete(convId);
          markConvStreaming(convId, false);
          clearConvAsks(convId);
          /* 异常结束不算任务完成,清掉可能残留的完成标识 */
          clearConvDone(convId);
          /* 异常中断:先把已执行的耗时定格(abort 会把 streaming 置 false,
           * 之后再算就拿不到本次请求的运行时间了) */
          const errElapsed = replyElapsedMs(msgOf(aiMsgId) ?? {});
          /* error 事件入模型(done:true),再把 running 工具段标记为中断;
           * 异常结束 → 已生成内容瞬间全显,不再逐批播放。 */
          player.abort(ev);
          /* 气泡下方留一条中断提示(可展开详情、可继续):toast 会一闪而过,
           * 异常中断在对话里必须留下常驻痕迹,否则用户只看到回复突然停住。 */
          patchMsg(convId, aiMsgId, {
            elapsedMs: errElapsed,
            startedAt: undefined,
            interrupt: {
              kind: 'error',
              message: interruptHeadline(ev.error),
              detail: interruptDetail(ev.error, reqModel, requestId),
              at: Date.now(),
            },
          });
          /* 中断状态立刻落盘:用户看到报错后很可能马上关窗,不能等 400ms debounce */
          flushNow();
          /* toast 只显示首句结论:错误详情可能是多行诊断(如「输出预算耗尽」
           * 会带上用量与操作指引),整段塞进这条无宽度限制的提示条会铺满屏幕;
           * 全文仍留在气泡下方的中断提示条里(可展开) */
          toastMsg(interruptHeadline(ev.error));
          /* 异常也算本轮结束:排队消息继续发(避免用户排队的消息永远卡住) */
          flushQueue(convId);
          break;
        }
        case 'tool_ask':
        case 'tool_form':
        case 'loop_detected':
          /* 工具授权确认 / ask_user 表单提问 / 循环检测确认:界面状态与提示音在 App
           * (按对话隔离,经 onAskEvent 交还);它们不进播放器的段模型。 */
          onAskEvent(ev, convId);
          break;
        case 'guidance':
        case 'guidance_lost': {
          const item = ev.guidanceId && pending.get(ev.guidanceId);
          if (!item) break;
          if (ev.kind === 'guidance') {
            pending.delete(item.id);
            showGuide(item, ev.content || item.text);
          } else restoreGuides([item]);
          break;
        }
        case 'ctx_budget': {
          /* 引擎每轮下发本轮的预算口径(窗口/固定开销/消息预算/触发点) */
          const b = { limit: ev.ctxLimit ?? 0, fixed: ev.ctxFixed ?? 0, budget: ev.ctxBudget ?? 0, trigger: ev.ctxTrigger ?? 0, est: ev.ctxEst ?? 0 };
          /* 按事件所属对话存:并发对话各自下发,只存一个值会互相盖(状态栏读到别人的刻度) */
          if (b.limit > 0) ctxBudgets.value = { ...ctxBudgets.value, [ev.convId || convId]: b };
          break;
        }
        case 'rollback':
          player.endRequest();
          /* agent:一次流式尝试失败(重试/超限重试/最终失败)后回滚该次已推送的段:
           * 半截思考/正文/工具占位整段移除,不再混进成功尝试的内容与后续历史。 */
          player.feed(ev);
          break;
        case 'model_retry':
          /* agent:模型调用失败(网络波动等),正在自动重试。失败的这一次尝试作废,
           * 气泡右下角的请求速度跟着收口(读数保持到重试的请求测出新值)。 */
          toastMsg(ev.content || '模型调用失败,正在重试');
          player.endRequest();
          break;
        case 'model_switched':
          if (ev.model) player.switchModel(ev.model);
          /* agent:工具循环进行中切换的模型已在下一次请求生效 */
          toastMsg(ev.content || '已切换模型,下一次请求生效');
          break;
        case 'context_compacted':
          /* 上下文已压缩。silent = 引擎的例行通知(微压缩/媒体降级/压缩结果):
           * 不弹提示条——它们是引擎行为,不是任务内容,每次都弹会盖住气泡正文。
           * 压缩过程本身由 chat:stream 的压缩卡片(tool_begin/progress/result)实时展示,
           * 这里只负责把摘要与覆盖条数回写进对话状态。 */
          if (!ev.silent) toastMsg(ev.content || '上下文已自动压缩');
          /* 只要拿到覆盖条数就回写进度:摘要生成失败时 summary 为空,若不记录,
           * 下轮请求仍从旧锚点开始 → 同样的旧消息被反复压缩、反复丢弃。
           * 摘要为空表示这段历史已无摘要可复用,沿用旧摘要(可能也是空)。 */
          if (typeof ev.coveredCount === 'number' && ev.coveredCount > 0) {
            compactedCount += ev.coveredCount;
            /* 同一任务内可能多次压缩:摘要为空(生成失败 / 仅清理工具结果)时的回退
             * 必须取对话当前已生效的摘要,不能用请求开始时的 compacted 快照 ——
             * 否则上一次压缩刚写回的摘要会被更旧的版本盖掉(过期摘要回退)。 */
            const current = chat.value.conversations.find((c) => c.id === convId);
            // 流式期间仍可编辑或删除消息,不能用旧请求的压缩结果覆盖变更后的历史。
            if (!requestConv || !current || !sameHistoryPrefix(requestConv.messages, current.messages, compactedCount)) break;
            patchConv(convId, {
              compacted: { summary: ev.summary || current.compacted?.summary || '', count: compactedCount },
            });
          }
          break;
        default:
          break;
      }
    });

    /* 停止生成:取消 Go 请求,保留已输出的内容(段模型即时闭合,不截断)。
     * done 已到达但气泡仍在播放时也允许「停止」——此时不再取消请求,
     * 直接把剩余内容瞬间全显收尾(否则消息会停在 streaming 态)。 */
    const doStop = () => {
      if (player.isCompleted()) return; // 已收尾过,无需重复
      if (!player.isFinished()) {
        player.markFinished();
        unsub?.();
        clearConvAsks(convId);
        go.main.App.StopStream(requestId);
        markConvStreaming(convId, false);
        finishGuides();
        /* 用户主动中断:耗时定格在中断这一刻(点「继续」会在此基础上继续累加) */
        const stopElapsed = replyElapsedMs(msgOf(aiMsgId) ?? {});
        /* 气泡下方同样留一条提示(可继续),与异常中断同构,
         * 让「为什么这条回复停在这里」在对话里可查 */
        patchMsg(convId, aiMsgId, {
          elapsedMs: stopElapsed,
          startedAt: undefined,
          interrupt: {
            kind: 'stopped',
            message: '已停止生成(用户主动中断)',
            detail: interruptDetail('用户主动中断本次回复,未完成的输出已保留', reqModel, requestId),
            at: Date.now(),
          },
        });
        /* 停止后用户常立刻关窗:中断状态立即落盘,否则重启后看不到这条提示 */
        flushNow();
      }
      /* 用户主动停止 → 已生成内容瞬间全显,不再逐批播放 */
      player.fastFinish();
      /* fastFinish 不走 onIdle，继续发送用户主动排队的普通消息。 */
      nextTick(() => flushQueue(convId));
    };
    streamStops.set(convId, doStop);
    streamGuides.set(convId, injectGuide);
    markConvStreaming(convId, true);
    /* 新一轮开始:清掉上一轮的完成标识 */
    clearConvDone(convId);

    /* 上下文预算:输入窗口按当前模型解析(设置里按模型设置 → 内置表 → 128K 兜底),
     * 输出上限仅在「模型列表 → 输出上限」有值时注入 max_tokens(0 = 不限制) */
    const maxContextTokens = resolveContextLimit(reqModel, settings.value.modelContexts);
    const maxOutputTokens = outputLimitFor(reqModel, settings.value.modelContexts) ?? 0;
    go.main.App.StartStream(
      buildStreamPayload({
        loopTask: aiMsgId,
        loopOriginal: opts.loopOriginal,
        loopGuides: resumeMsg?.guides?.map(g => g.key || g.text),
        loopCheckpoint: resumeMsg?.segments?.reduce<string | undefined>((last, s) =>
          s.type === 'tool' && s.tool === 'loop_verify' && s.loopReport ? s.loopReport : last, undefined),
        permissionMode: chat.value.conversations.find(c => c.id === convId)?.permissionMode ?? settings.value.permissionMode,
        loopMode: !!chat.value.conversations.find((c) => c.id === convId)?.loopMode,
        prompt,
        history,
        model: reqModel,
        convId,
        requestId,
        thinking,
        maxContextTokens,
        maxOutputTokens,
        compactedSummary: compacted?.summary || '',
        compactedCount,
        images,
        files,
      })
    );
  };

  return {
    streamRate,
    tokRates,
    liveTokRates,
    ctxBudgets,
    streamingConvIds,
    doneConvIds,
    markConvDone,
    clearConvDone,
    stopConvStream,
    sendGuide,
    sendPrompt,
  };
}
