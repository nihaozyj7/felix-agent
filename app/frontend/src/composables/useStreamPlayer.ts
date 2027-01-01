import type { Ref } from 'vue';
import {
  applyStreamEvent,
  buildPlayView,
  closeStreamModel,
  replayEvents,
  segmentsToFullText,
  segmentsToThink,
} from '../streamModel';
import type { ReplyStreamModel } from '../streamModel';
import type { ChatMessage, ReplyStats, Seg } from '../types';
import type { WailsStreamEvent, WailsUsage } from '../wails.d';
import { nextStopAfter, scanBatchStops } from '../utils/sentences';
import { argUnits, avgTokRate, dropLegacyTokenCalibration, learnTokenRatio, outputUnits, recordSpeed, tokenRatio } from '../utils/speed';
import { perfMark } from '../utils/perfProbe';

/**
 * 一次流式回复的「渲染播放器」(从 App.vue 的 sendPrompt 闭包里抽出):
 *
 * 数据层与播放层分离——
 *  - 数据层:段模型由事件驱动累积(append-only,多块收多快,不阻塞界面),
 *    eventLog 保留全部事件,乱序到达(seq 倒退)时按 seq 排序全量重放,自愈重建;
 *  - 播放层:按「批」推进(段内按句子/短句切分,见 utils/sentences),一次揭示一整批,
 *    批内不出现半句;节奏跟随本次流式输出的真实到达速率。思考段不参与播放。
 *
 * 调用方(App)负责:创建占位消息、订阅 chat:stream 事件并分派给本模块、
 * 收尾时的标题生成与 git 提交(onFinished)、本轮结束后发排队消息(onIdle)。
 */

/** 实时速率滑动窗口(ms):用最近一段时间的数据到达速率估算播放节奏 */
const RATE_WINDOW_MS = 2000;
/** 速率采样的最短时间跨度(ms),过短会抖动 */
const MIN_RATE_SAMPLE_MS = 200;
/** 播放速率上限(字符/秒):防止极快输出时字幕式闪动 */
const MAX_STREAM_RATE = 1200;
/** 每秒最少/最多揭示的批数 */
const MIN_BPS = 1.5;
const MAX_BPS = 30;
/** done 之后补完剩余批次的时间预算(ms) */
const CATCHUP_BUDGET_MS = 1500;

/* ---- 平滑播放(字符级连续推进)----
 * 按批揭示的节奏是「每 300~500ms 跳出 14~100 个字」,阅读时是一跳一跳的;
 * 平滑模式改成逐字符推进:播放位置是浮点游标,每帧按时间推进,数据一到就流出来,
 * 不再等「凑够一批」。
 *
 * 关键是播放位置要恒定滞后数据末尾一段时间(SMOOTH_TAU_MS):若播放速率与到达速率
 * 相等,游标会反复追到数据末尾后干等下一块,顿挫反而更密。这里用指数逼近——
 * 每帧走「剩余距离」的一部分:数据突增时自动加快追赶,数据变慢时自然降速,
 * 永不越过已到达的内容。
 *
 * 该常数就是「屏幕上的文字滞后真实数据多少毫秒」(指数逼近的稳态时间滞后 ≈ tau,
 * 与到达速率无关):用户要求延迟控制在 150ms 内。端到端延迟 = tau + rAF 相位(≤17)
 * + 渲染那一帧(≤17) + 浏览器绘制(≤17),取 80ms 后整体约 130ms,留出余量。
 * 调大更顺滑但延迟感更明显,调小则在大块数据到达时会看出跳变——小于批到达间隔
 * (~80ms)就会重新出现一顿一顿。思考段与正文段共用这条游标(同一个常数)。 */
const SMOOTH_TAU_MS = 80;
/** done 之后的时间常数(ms):剩余内容在约 3 倍该时间内连续播完,不做瞬间全显 */
const SMOOTH_DONE_TAU_MS = 50;
/** token 速率滑动窗口(ms):状态行 tok/s 的统计口径 */
const TOKEN_RATE_WINDOW_MS = 60000;
/** 气泡右下角「本次请求速度」的刷新间隔(ms) */
const REQ_RATE_TICK_MS = 500;
/** 认读数的最短时间跨度(ms):首个增量到达还不满 1 秒时,分子(B)还很小、
 *  分母(S)也还很小,这个比值误差最大 —— 此时**不发布新值**,继续显示上一次读数。
 *  这正是用户要的「不主动置为 ~、只在速度变化时更新」。 */
const REQ_RATE_MIN_SPAN_MS = 1000;
/** 显示迟滞:新算出的速度与当前显示值相差不足 max(2 t/s, 10%)时不刷新。
 *  累计平均(B/S)在同一个请求里也会因为分片到达节奏有百分之几的摆动,
 *  每 500ms 跟着变一次,看起来就是在闪。 */
const REQ_RATE_MIN_DELTA = 2;
const REQ_RATE_REL_DELTA = 0.1;

export interface StreamPlayerOptions {
  /** 消息归属(写回时用) */
  msgId: string;
  /** 发起请求时的模型名(速度样本记到该模型上,播放期间切模型也不串) */
  model: string;
  /** 初始播放速率(字符/秒):取该模型最近回复的平均输出速度 */
  initialRate: number;
  /** 状态行 tok/s 显示值(由 App 持有,收尾时定格) */
  tokRate: Ref<number>;
  /** 气泡右下角的「当前请求速度」(token/秒):**从本次请求首字到达算起的平均速度**;
   *  分子 = 已到达的字符单位 × 该模型的换算比例(配置项 wrc-token-ratio,逐轮配对学习),
   *  请求结束(该轮 usage 到达)时用真实 completionTokens 定稿冻结,界面继续显示这个读数
   *  (不退回占位「~」,只有一次都没测到过时才是「~」)。整轮结束后界面改用真实
   *  usage ÷ 总耗时算出的总平均速度(见 MessageItem 的 rateText),与状态行
   *  「最近一分钟窗口速率」是两个用途。 */
  liveTokRate: Ref<number>;
  /** 写回消息(patchMsg 绑定) */
  patch: (patch: Partial<ChatMessage>) => void;
  /** done 后的收尾:耗时落定 + 标题生成 + 自动 git 提交(带本次请求的用量与耗时) */
  onFinished: (stats: ReplyStats | undefined) => void;
  /** 本轮全部结束(播放完 / 打断):发排队消息 */
  onIdle: () => void;
  /** 移除停止句柄(done 后气泡仍在播放时仍可被「停止/立即发送」收尾) */
  clearStopHandle: () => void;
  /** 续写已有气泡(「继续」):气泡里已完成的段原样保留,新事件追加在其后。
   *  这些段的正文已显示过,播放游标预置为全文长度,不再逐批重播。 */
  initialSegments?: Seg[];
  /** 段轮次偏移:已有段占用了 round 0..N,新事件的 round 需整体后移,
   *  否则与旧段混进同一个渲染块(正文/工具条会挤在一起)。 */
  roundOffset?: number;
  /** 平滑播放(逐字符连续推进,默认开启):关掉则回到「按批揭示」的旧节奏
   *  (设置里的「平滑流式输出」开关,见 Settings.smoothStream)。 */
  smooth?: boolean;
}

export interface StreamPlayer {
  /** 段事件:更新段模型并同步界面 */
  feed: (ev: WailsStreamEvent) => void;
  /** done:闭合所有段并由播放器播完剩余内容 */
  markDone: (ev: WailsStreamEvent) => void;
  /** error:已生成内容瞬间全显收尾 */
  abort: (ev: WailsStreamEvent) => void;
  /** 立即收尾(用户停止 / 异常):剩余内容瞬间全显 */
  fastFinish: () => void;
  /** 输出增量采样(思考/正文原文):累进本次请求的字符单位(= 速度分子),正文同时驱动播放节奏 */
  sampleRate: (text: string, isText: boolean) => void;
  /** 工具参数增量(只有字符数):同样计入本次请求的输出 token(参数的字符单位) */
  sampleArgDelta: (chars: number) => void;
  /** 本次模型请求结束(该轮 usage 到达):按**这一轮**真实 completionTokens 更新该模型的
   *  换算比例,再用真实 token 定稿并冻结读数,界面保留它直到下一次请求测出新值。
   *  realTokens 缺省时用估算值定稿。 */
  endRequest: (realTokens?: number) => void;
  switchModel: (model: string) => void;
  /** 是否已收尾(停止过) */
  isCompleted: () => boolean;
  /** 是否已收到 done/error(不再接收新事件) */
  isFinished: () => boolean;
  /** 标记为已结束(用户主动停止时) */
  markFinished: () => void;
}

export function createStreamPlayer(opts: StreamPlayerOptions): StreamPlayer {
  /* 平滑播放默认开启(逐字符),只有显式传 false 才回到按批揭示 */
  const smooth = opts.smooth !== false;
  /* 续写模式(「继续」):从已有段序列继续累积,已完成的段不可变(只在其后追加) */
  let smodel: ReplyStreamModel = { segments: opts.initialSegments ? [...opts.initialSegments] : [], done: false };
  let eventLog: WailsStreamEvent[] = [];
  let lastSeq = 0; // 已处理的最大事件序号
  let finished = false; // 已结束(不再接收新事件)

  /** 段轮次偏移:续写时旧段已占用 round 0..N,新事件整体后移,避免与旧段混块 */
  const shiftRound = (ev: WailsStreamEvent): WailsStreamEvent => {
    const off = opts.roundOffset ?? 0;
    if (!off) return ev;
    return {
      ...ev,
      ...(typeof ev.round === 'number' ? { round: ev.round + off } : {}),
      /* 段 id 也必须一起改名:后端每次请求都从 round 0 重新编号,续写(「继续」)的新请求
       * 正则会生成与旧段完全相同的 segId(think-0-1 / text-0)。段模型按 id 找段并追加增量,
       * 撞名后所有新思考/正文都会被追加进旧段——表现就是「整轮输出与思考全塞进最后一个
       * 思考过程」。这里给新段加命名空间,与旧段彻底隔开。
       * 只改 segId(纯前端渲染用),callId 是后端审批回传的凭据,绝不能动。
       * 工具事件同理:后端下发的 segId 为空,段 id 默认取 callId,这里也补一个
       * 命名空间 segId,否则新工具段的 callId 会与旧段撞名并覆盖旧段。 */
      ...(ev.segIds
        ? { segIds: ev.segIds.map((id) => `r${off}-${id}`) }
        : ev.segId
        ? { segId: `r${off}-${ev.segId}` }
        : ev.callId
          ? { segId: `r${off}-${ev.callId}` }
          : {}),
    };
  };

  /* ---- 实时速率测量:分批节奏跟随本次流式输出的真实到达速率 ----
   * 数据到达速率 ≈ 模型真实生成速度(经网络传输)。按 RATE_WINDOW_MS 滑动窗口
   * 统计**正文(text)**增量的到达速率,playTick 据此换算「每秒展示多少批」。
   * 只统计正文:思考段不参与播放,若把它的字符也算进来(通常占 90% 以上),
   * 会把这个速率抬得远高于正文真实输出速度,正文就会一坨一坨地蹦出来。 */
  let liveRate = opts.initialRate;
  let rateChars = 0; // 已计入播放速率采样的正文字符总数
  let ratePoints: Array<{ t: number; chars: number }> = [];

  /* ---- token 速率(状态行「tok/s」+ 气泡右下角「本次请求速度」) ----
   * 口径(用户定的):S = 本次请求首个输出增量到达 → 现在;B = 这段期间已传输的
   * **输出 token**(思考 + 正文 + 工具参数),速度 = B ÷ S。
   *
   * 流式过程拿不到真实 usage,所以 B 只能是「字符单位 × 该模型的换算比例」:
   *  - 字符单位由 utils/speed 的 outputUnits 直接测量(中文等全角 1、其余 0.5),
   *    与分词器无关,同一段文本永远是同一个值 —— 读数不会因为内容形态而乱跳;
   *  - 换算比例是持久化配置项(wrc-token-ratio),每轮请求结束用**这一轮**的真实
   *    completionTokens ÷ 本轮单位量更新(配对说明见 learnTokenRatio),
   *    于是第一次预估用的也是「本模型学到过的比例」,而不是硬编码常数。
   * 请求结束那一刻直接用真实 completionTokens 定稿并冻结,界面继续显示这个读数,
   * 直到下一次请求测出新值 —— 不置 0、不退回占位「~」,空档期一律保持上一次读数。
   *
   * 两个用途分开:状态行 tokRate = 整个气泡最近一分钟的窗口平均(跨请求);
   * 气泡右下角 liveTokRate = 本次请求的累计平均(工具循环里每轮各算各的)。 */
  dropLegacyTokenCalibration();
  /** 该模型当前的换算比例(每单位 token 数);学到新值后就地更新,下一轮起生效 */
  let activeModel = opts.model;
  let mixedModels = false;
  let curRatio = tokenRatio(activeModel);
  /** 状态行窗口:累计字符单位与采样点(换算 token 时用当前比例,比例更新后旧点也重算) */
  let tokUnits = 0;
  let tokPoints: Array<{ t: number; u: number }> = [];
  /* 当前这次请求的计量:首字到达时刻(0 = 本次请求还没开始吐)、已到达的字符单位、
   * 本轮锁定的换算比例(请求内不变,读数才平滑;学到的新比例下一轮生效) */
  let reqStartAt = 0;
  let reqUnits = 0;
  let reqRatio = curRatio;
  let reqActive = false;

  /** 记一笔本次请求的输出(字符单位)与状态行窗口采样 */
  const addUnits = (units: number, now: number) => {
    if (units <= 0) return;
    if (!reqActive) {
      reqActive = true;
      reqStartAt = now;
      reqUnits = 0;
      reqRatio = curRatio;
    }
    reqUnits += units;
    tokUnits += units;
    tokPoints.push({ t: now, u: tokUnits });
    const tokCutoff = now - TOKEN_RATE_WINDOW_MS;
    while (tokPoints.length > 1 && tokPoints[0].t < tokCutoff) tokPoints.shift();
  };

  /** 本次请求的实时速度(token/秒)= 已到达的字符单位 × 本轮比例 ÷ 首字至今的秒数 */
  const reqRate = (now: number): number => {
    const sec = (now - reqStartAt) / 1000;
    if (sec <= 0) return 0;
    return (reqUnits * reqRatio) / sec;
  };

  /** 发布本次请求速度:样本够、且与当前显示值真的变了才刷新(见上面两条常量的注释) */
  const publishReqRate = (now: number) => {
    /* 请求之间的空档(等工具执行):读数原地冻结,不置 0、不退回「~」 */
    if (!reqActive || reqStartAt <= 0) return;
    if (now - reqStartAt < REQ_RATE_MIN_SPAN_MS) return;
    const next = reqRate(now);
    if (!Number.isFinite(next) || next <= 0) return;
    const prev = opts.liveTokRate.value;
    if (prev > 0 && Math.abs(next - prev) < Math.max(REQ_RATE_MIN_DELTA, prev * REQ_RATE_REL_DELTA)) return;
    opts.liveTokRate.value = Math.max(1, Math.round(next));
  };

  const recomputeTokRate = () => {
    const now = performance.now();
    publishReqRate(now);
    /* 状态行的「最近一分钟窗口速率」:单位量按当前比例换成 token 后算速率 */
    if (tokPoints.length < 2) {
      opts.tokRate.value = 0;
      return;
    }
    const last = tokPoints[tokPoints.length - 1];
    const a = tokPoints[0];
    const span = (last.t - a.t) / 1000;
    if (span >= 1) opts.tokRate.value = ((last.u - a.u) * curRatio) / span;
  };
  let tokTimer = window.setInterval(recomputeTokRate, REQ_RATE_TICK_MS);
  const stopTokTimer = () => {
    if (tokTimer) {
      window.clearInterval(tokTimer);
      tokTimer = 0;
    }
  };
  /** 本次请求结束(该轮 usage 到达 / done):先用**这一轮**的真实 completionTokens
   *  更新该模型的换算比例,再用真实 token 定稿本次读数并冻结。下一次增量到达即开始
   *  新一次请求的计量。realTokens 是本轮真实输出 token(拿不到时退回估算值)。
   *
   *  这里是**唯一**的比例学习点:真实 token 与字符单位必须覆盖同一轮输出。
   *  不要挪到整轮收尾(onPlayComplete)—— 那里只有最后一轮的 usage,而单位量是整轮
   *  累计的,配对一错比例就整体偏小 N 倍(N = 本轮请求数),之后所有读数都差 N 倍。 */
  const endRequest = (realTokens?: number) => {
    if (reqActive && reqStartAt > 0) {
      const span = performance.now() - reqStartAt;
      const real = realTokens && realTokens > 0 ? realTokens : 0;
      if (real > 0) {
        curRatio = learnTokenRatio(activeModel, real, reqUnits);
        /* 跨度太短的请求不更新读数(样本不足,算出来没有代表性) */
        if (span >= REQ_RATE_MIN_SPAN_MS) {
          opts.liveTokRate.value = Math.max(1, Math.round(real / (span / 1000)));
        }
      } else if (span >= REQ_RATE_MIN_SPAN_MS) {
        const est = reqUnits * reqRatio;
        if (est > 0) opts.liveTokRate.value = Math.max(1, Math.round(est / (span / 1000)));
      }
    }
    reqActive = false;
    reqStartAt = 0;
    reqUnits = 0;
  };
  opts.tokRate.value = 0;
  opts.liveTokRate.value = 0;

  /** 输出增量(思考/正文):累进速度分子(字符单位),正文增量同时驱动播放节奏 */
  const sampleRate = (text: string, isText: boolean) => {
    if (!text) return;
    const now = performance.now();
    addUnits(outputUnits(text), now);
    /* 播放节奏只用正文增量估算(思考不参与播放,算进来会让正文成坨蹦出) */
    if (!isText) return;
    rateChars += text.length;
    ratePoints.push({ t: now, chars: rateChars });
    const cutoff = now - RATE_WINDOW_MS;
    while (ratePoints.length > 1 && ratePoints[0].t < cutoff) ratePoints.shift();
    if (ratePoints.length >= 2) {
      const first = ratePoints[0];
      const last = ratePoints[ratePoints.length - 1];
      const dt = (last.t - first.t) / 1000;
      if (dt >= MIN_RATE_SAMPLE_MS / 1000) {
        const r = (last.chars - first.chars) / dt;
        if (r >= 1) liveRate = Math.min(r, MAX_STREAM_RATE);
      }
    }
  };

  /** 工具参数增量(模型在写 write/edit 的参数):同样算输出 token,按长度折成字符单位 */
  const sampleArgDelta = (chars: number) => {
    if (chars <= 0) return;
    addUnits(argUnits(chars), performance.now());
  };

  /* ---- 分批播放(严格段序,句/短句为一批) ---- */
  const playCursor = new Map<string, number>(); // segId -> 已显示字符数(总是落在批边界上)
  /* 续写模式:已有正文段/思考段视为「已播完」(游标 = 全文长度),避免重播旧内容。
   * 思考段必须一起预置:平滑模式下思考段也参与播放,漏了它会把整段旧思考重新打一遍。 */
  for (const s of opts.initialSegments || []) {
    if (s.type === 'text' || s.type === 'think') playCursor.set(s.id, s.text.length);
  }
  const playScans = new Map<string, { scanned: number; stops: number[] }>(); // segId -> 分批扫描状态
  let playRaf = 0;
  let lastReveal = 0; // 上一批揭示的时间戳(节奏控制)
  let lastTickTs = 0; // 上一帧时间戳(平滑模式的 dt 来源)
  let playCompleted = false; // 播放已结束(收尾或打断)
  /* done 事件的收尾数据(播放完/打断时统一使用) */
  let lastUsage: WailsUsage | undefined;
  let lastFirstMs = 0;
  let lastTotalMs = 0;

  /* 构建播放视图(text 段截断到已播字符,播放中段 open=true,播完闭合;
   * 平滑模式下思考段同样截断成逐字,按批模式下思考原样透传)。平滑模式的游标是浮点,
   * 这里向下取整再交给视图,否则 slice 的隐式取整与 chars===0 判断会打架(半字符会让段被当成「已开播」)。 */
  const buildPlayViewLocal = () => {
    if (!smooth) return buildPlayView(smodel.segments, playCursor);
    const floored = new Map<string, number>();
    for (const [k, v] of playCursor) floored.set(k, Math.floor(v));
    return buildPlayView(smodel.segments, floored, { revealThink: true });
  };

  /** 参与播放的段:正文段恒参与;平滑模式下思考段也参与(思考正文逐字流入)。
   *  按批模式下思考段的游标不推进,必须排除在播放队列之外(否则它会永久挡在队首)。 */
  const participates = (s: Seg): s is Extract<Seg, { type: 'think' | 'text' }> =>
    s.type === 'text' || (smooth && s.type === 'think');

  /* 待播内容:正文段 + (平滑模式)思考段 */
  const hasPending = (): boolean =>
    smodel.segments.some((s) => participates(s) && (playCursor.get(s.id) ?? 0) < s.text.length);

  /** 取某段的分批边界;段已闭合(不再增长)时把末尾残余一并作为最后一批 */
  const stopsFor = (seg: Extract<Seg, { type: 'think' | 'text' }>): number[] => {
    let st = playScans.get(seg.id);
    if (!st) {
      st = { scanned: 0, stops: [] };
      playScans.set(seg.id, st);
    }
    st.scanned = scanBatchStops(seg.text, st.scanned, st.stops);
    const tail = st.stops.length > 0 ? st.stops[st.stops.length - 1] : 0;
    if (!seg.open && tail < seg.text.length) return [...st.stops, seg.text.length];
    return st.stops;
  };

  /** 下一批的间隔(ms):跟随实时生成速率换算为「批/秒」;done 后在预算内补完剩余批次 */
  const batchIntervalMs = (stops: number[]): number => {
    const k = stops.length;
    const from = Math.max(0, k - 9);
    const gap = k >= 2 ? (stops[k - 1] - stops[from]) / (k - 1 - from) : 24;
    const bps = Math.min(MAX_BPS, Math.max(MIN_BPS, liveRate / Math.max(gap, 8)));
    let interval = 1000 / bps;
    if (finished) {
      let chars = 0;
      for (const s of smodel.segments) {
        if (s.type === 'text') {
          chars += Math.max(0, s.text.length - (playCursor.get(s.id) ?? 0));
        }
      }
      const remain = Math.max(1, Math.ceil(chars / Math.max(gap, 8)));
      interval = Math.min(interval, Math.max(16, CATCHUP_BUDGET_MS / remain));
    }
    return interval;
  };

  /* ---- 渲染合批:每帧最多 patch 一次 ----
   * 事件到达与播放推进可能在同一帧叠加,合批后统一走 rAF,一帧只刷一次界面。
   * streaming 用 !playCompleted:接收中与 done 后收尾播放期间都保持 true。 */
  let renderRaf = 0;
  let renderDirty = false;
  const scheduleRender = () => {
    if (renderDirty) return;
    renderDirty = true;
    renderRaf = requestAnimationFrame(() => {
      renderRaf = 0;
      renderDirty = false;
      /* 归因打点:这一帧要跑整棵消息树的 diff + Markdown 重渲染,
       * 长时间卡顿的 nearMark 多半落在这里(见 utils/perfProbe) */
      perfMark('stream-patch');
      opts.patch({
        segments: smodel.segments,
        view: buildPlayViewLocal(),
        streaming: !playCompleted,
      });
    });
  };
  const cancelRender = () => {
    if (renderRaf) {
      cancelAnimationFrame(renderRaf);
      renderRaf = 0;
    }
    renderDirty = false;
  };

  /* ---- 兜底收尾:rAF 停摆时「本轮结束」也必须处理完 ----
   * 窗口最小化/切到后台时 Chromium 暂停 requestAnimationFrame,而播放推进完全靠 rAF:
   * onPlayComplete 永远不触发 → 耗时落定、排队消息 flush、自动 git 提交全部停住,
   * 气泡一直显示「生成中」,直到用户把窗口切回来才补齐(发出去就最小化是最常见用法)。
   * 标题生成早就不依赖 rAF 了,收尾同样不能依赖:定时器在后台仍会触发,
   * 到点若还没播完就直接走完整收尾。 */
  let idleFinishTimer = 0;
  const clearIdleFinish = () => {
    if (idleFinishTimer) {
      clearTimeout(idleFinishTimer);
      idleFinishTimer = 0;
    }
  };
  const scheduleIdleFinish = () => {
    if (idleFinishTimer || playCompleted) return;
    /* 预估剩余播放时长 + 2s 余量,上限 15s(内容早就到齐了,再慢也该收尾) */
    const remain = Math.max(0, totalTextLen() - playedChars());
    const perChar = liveRate > 0 ? 1000 / liveRate : 20;
    const delay = Math.min(15000, Math.max(3000, remain * perChar + 2000));
    idleFinishTimer = window.setTimeout(() => {
      idleFinishTimer = 0;
      if (playCompleted) return;
      /* 走完整收尾(全量闭合 + onFinished 里的耗时落定/git 提交 + onIdle 的排队发送)。
       * 不能用 fastFinish —— 那是「停止/异常」语义,不触发 onFinished/onIdle。 */
      onPlayComplete();
    }, delay);
  };

  /* 播放完成(仅 done 后调用):最终收尾——全量闭合视图、落 text/think/stats、
   * 记录速度样本、交回调做标题生成与 git 提交 */
  const onPlayComplete = () => {
    if (playCompleted || !finished) return;
    playCompleted = true;
    clearIdleFinish();
    opts.clearStopHandle();
    cancelRender();
    const closed = closeStreamModel(smodel);
    /* 归因打点:收尾这一次 patch 会关闭全部段、落全文并触发大范围重渲染 */
    perfMark('play-complete');
    const stats: ReplyStats | undefined = lastUsage
      ? {
          promptTokens: lastUsage.promptTokens,
          completionTokens: lastUsage.completionTokens,
          cacheHitTokens: lastUsage.cacheHitTokens,
          cacheMissTokens: lastUsage.cacheMissTokens,
          thinkingTokens: lastUsage.reasoningTokens || 0,
          firstMs: lastFirstMs,
          totalMs: lastTotalMs,
        }
      : undefined;
    opts.patch({
      segments: closed.segments,
      view: undefined,
      /* 冗余落 text/think:复制按钮与旧数据/持久化兼容 */
      text: segmentsToFullText(closed.segments),
      think: segmentsToThink(closed.segments),
      streaming: false,
      ...(stats ? { stats } : {}),
    });
    /* 记录本次回复输出速度(字符/秒):供下一次该模型的气泡渲染播放速率 */
    // 跨模型气泡的累计耗时不能归给任一模型。
    if (!mixedModels && lastTotalMs > 0) {
      recordSpeed(
        opts.model,
        segmentsToFullText(closed.segments).length + segmentsToThink(closed.segments).length,
        lastTotalMs
      );
    }
    /* 收尾:停止 token 速率采样,把状态行的 tok/s 定格为本次回复的整体输出速率
     * (真实 completionTokens ÷ 后端总耗时)。换算比例的学习已经在每轮 endRequest 里
     * 逐轮配对完成,这里不再重复记录 —— 拿最后一轮的 usage 去除整轮累计单位量会让比例
     * 整体偏小 N 倍,是旧实现读数差几倍的根因。 */
    stopTokTimer();
    /* 气泡右下角的「本次请求速度」到此不再变化(endRequest 已把它定稿冻结)。
     * 整轮完全结束后界面改用「真实 completionTokens ÷ 后端总耗时」的总平均速度,
     * 那份数据在消息的 stats 上,不再走这个 ref。 */
    if (lastUsage && lastTotalMs > 0 && lastUsage.completionTokens > 0) {
      opts.tokRate.value = avgTokRate(lastUsage.completionTokens, lastTotalMs);
    }
    opts.onFinished(stats); /* 耗时落定 + 标题生成 + git 提交 */
    /* 本轮「全部结束」(接收完 + 播放完):若用户在此期间的发送已排队,自动发出队首 */
    opts.onIdle();
  };

  /* ---- 平滑推进(字符级) ---- */

  /** 数据层已经走过某段思考(它后面还有别的段)时,把它的播放游标直接推到末尾。
   *
   *  两件事都由它保证:
   *  1. 那张卡片在这一刻就会收起(判定见 streamModel.pickLiveThink)——思考在数据层已经结束,
   *     播放游标再怎么滞后也不该让卡片继续挂着;先把游标推满,收起动画拿到的就是完整正文,
   *     不会在收起的一瞬间看起来像吞掉了尾巴。
   *  2. 不推的话,这些「看不见的待播字符」会继续占着播放队列:后面的正文/工具段(乃至下一段
   *     思考)都要等它播完才轮到,一条静默的尾巴能拖住几百毫秒。队首只有最后一段仍开放的
   *     思考才需要逐字揭示,其余都是历史。 */
  const settlePassedThinks = () => {
    const last = smodel.segments.length - 1;
    for (let i = 0; i < last; i++) {
      const s = smodel.segments[i];
      if (s.type === 'think') playCursor.set(s.id, s.text.length);
    }
  };

  /** 已到达的总字符数(正文段 + 平滑模式下的思考段) */
  const totalTextLen = (): number => {
    let n = 0;
    for (const s of smodel.segments) if (participates(s)) n += s.text.length;
    return n;
  };

  /** 已播字符数(浮点合计) */
  const playedChars = (): number => {
    let n = 0;
    for (const s of smodel.segments) {
      if (participates(s)) n += Math.min(playCursor.get(s.id) ?? 0, s.text.length);
    }
    return n;
  };

  /** 按时间推进播放游标(浮点)。返回「视图是否有可见变化」(向下取整后字符数变了)。
   *  推进量的分配严格按段序:一段播满才轮到下一段,与批模式保持一致。 */
  const advanceSmooth = (dtMs: number): boolean => {
    settlePassedThinks();
    const total = totalTextLen();
    const played = playedChars();
    if (total - played <= 0) return false;
    /* 指数逼近数据末尾:稳态滞后 ≈ 恒定的 tau 毫秒(见 SMOOTH_TAU_MS 注释的延迟预算) */
    const tau = finished ? SMOOTH_DONE_TAU_MS : SMOOTH_TAU_MS;
    let next = played + (total - played) * (1 - Math.exp(-dtMs / Math.max(tau, 1)));
    /* 渐近性质会让最后不到 1 个字符永远补不上(数据停止增长时就定格在半截),
     * 距离不足 1 字符时直接吸附到末尾 */
    if (total - next < 1) next = total;
    let delta = next - played;
    if (delta <= 0) return false;
    for (const s of smodel.segments) {
      if (delta <= 0) break;
      if (!participates(s)) continue;
      const cur = playCursor.get(s.id) ?? 0;
      const room = s.text.length - cur;
      if (room <= 0) continue;
      const add = Math.min(room, delta);
      playCursor.set(s.id, cur + add);
      delta -= add;
    }
    return Math.floor(next) > Math.floor(played);
  };

  /* 播放一帧:
   *  - 平滑模式:按 dt 连续推进浮点游标(逐字符流式出现);
   *  - 批模式(设置里关掉平滑):按「批」推进,段内按句子/短句切分,批内整体出现。
   * 两种模式都只推正文段——思考段不参与播放。 */
  const playTick = (ts: number) => {
    playRaf = 0;
    const dt = lastTickTs > 0 ? Math.min(80, Math.max(0, ts - lastTickTs)) : 16;
    lastTickTs = ts;

    if (smooth) {
      const total = totalTextLen();
      const played = playedChars();
      if (finished && played >= total) {
        onPlayComplete();
        return;
      }
      const shown = advanceSmooth(dt);
      if (shown) scheduleRender();
      /* 待播字符已清零(模型在思考 / 网络停顿)才停掉 rAF,由下一次 feed 重新拉起;
       * 只要还有字要出就连续跑——停下来等 feed 重启会额外多等一帧,而这正是
       * 「延迟感」的来源之一。剩余不足 1 字符时 advanceSmooth 会吸附到末尾,不会空转。 */
      if (!finished && total <= played) {
        playRaf = 0;
        return;
      }
      playRaf = requestAnimationFrame(playTick);
      return;
    }

    let pending: Extract<Seg, { type: 'text' }> | null = null;
    for (const s of smodel.segments) {
      if (s.type !== 'text') continue;
      if ((playCursor.get(s.id) ?? 0) < s.text.length) {
        pending = s;
        break;
      }
    }
    if (!pending) {
      onPlayComplete();
      return;
    }
    const stops = stopsFor(pending);
    const cur = playCursor.get(pending.id) ?? 0;
    const next = nextStopAfter(stops, cur);
    /* 到点才揭示下一批;当前段尚无完整句可显时保持等待(新内容到达后自然推进) */
    if (next !== undefined && ts - lastReveal >= batchIntervalMs(stops)) {
      playCursor.set(pending.id, next);
      lastReveal = ts;
      scheduleRender();
    }
    if (hasPending()) {
      playRaf = requestAnimationFrame(playTick);
    } else {
      onPlayComplete();
    }
  };

  /* 启动播放:有未播完段则开始播放;否则(done 已到且内容已播完)直接收尾 */
  const ensurePlay = () => {
    if (playCompleted) return;
    if (hasPending()) {
      if (!playRaf) {
        lastReveal = 0;
        lastTickTs = 0;
        playRaf = requestAnimationFrame(playTick);
      }
    } else if (finished) {
      onPlayComplete();
    }
  };

  /* 立即收尾(停止/异常):剩余内容瞬间全显,不再逐批播放。
   * 与 onPlayComplete 一致地冗余落 text/think(编辑/复制/持久化兼容)。 */
  const fastFinish = () => {
    playCompleted = true;
    clearIdleFinish();
    opts.clearStopHandle();
    stopTokTimer();
    endRequest();
    cancelRender();
    if (playRaf) {
      cancelAnimationFrame(playRaf);
      playRaf = 0;
    }
    const closed = closeStreamModel(smodel);
    opts.patch({
      segments: closed.segments,
      view: undefined,
      text: segmentsToFullText(closed.segments),
      think: segmentsToThink(closed.segments),
      streaming: false,
    });
  };

  /** 段事件:应用到模型并同步界面(数据到多少收多少,不阻塞) */
  const feed = (evIn: WailsStreamEvent) => {
    const ev = shiftRound(evIn);
    // 重试可能复用同一轮的段 ID，不能沿用上一次播放的游标和断句位置。
    if (ev.kind === 'rollback') {
      for (const id of ev.segIds || []) {
        playCursor.delete(id);
        playScans.delete(id);
      }
    }
    const seq = ev.seq ?? 0;
    eventLog.push(ev);
    if (seq > 0 && seq < lastSeq) {
      // 乱序到达:按 seq 排序全量重放,保证段序列正确
      smodel = replayEvents(eventLog, opts.initialSegments);
    } else {
      lastSeq = seq;
      smodel = applyStreamEvent(smodel, ev);
    }
    /* 渲染视图由播放器推进;这里同步 view,若前面的文本段已播完,工具段/新内容
     * 需随数据到达立即显示。合批:只标记「需要刷新」。 */
    /* 先结算「数据层已走过」的思考段:卡片要在这一帧就收起,收起动画也要拿到完整正文 */
    settlePassedThinks();
    scheduleRender();
    ensurePlay();
  };

  /** done:闭合所有打开的段,剩余内容由播放器播完(onPlayComplete 统一收尾)。
   * 注意不能走 feed(它会 patch streaming:false 造成一帧全显闪烁)。 */
  const markDone = (evIn: WailsStreamEvent) => {
    const ev = shiftRound(evIn);
    finished = true;
    /* 本轮请求到此结束:请求速度定稿冻结(工具循环里该轮 usage 已先一步结束时这里是空操作) */
    endRequest();
    eventLog.push(ev);
    smodel = applyStreamEvent(smodel, ev);
    lastUsage = ev.usage;
    lastFirstMs = ev.firstMs ?? 0;
    lastTotalMs = ev.totalMs ?? 0;
    /* 剩余批次由 batchIntervalMs(finished=true) 在 CATCHUP_BUDGET_MS 预算内补完,
     * 既不会瞬间全量跳变,也不会无限拖。 */
    ensurePlay();
    /* rAF 可能已被浏览器暂停(窗口最小化/切后台):安排一次兜底收尾,
     * 到点还没播完就直接收口,不让「本轮结束」卡在播放动画上。 */
    scheduleIdleFinish();
  };

  /** error:异常结束 → 已生成内容瞬间全显,不再逐批播放 */
  const abort = (evIn: WailsStreamEvent) => {
    const ev = shiftRound(evIn);
    finished = true;
    eventLog.push(ev);
    smodel = applyStreamEvent(smodel, ev);
    fastFinish();
  };

  return {
    feed,
    markDone,
    abort,
    fastFinish,
    sampleRate,
    sampleArgDelta,
    endRequest,
    switchModel(model) {
      if (!model || model === activeModel) return;
      endRequest();
      mixedModels = true;
      activeModel = model;
      curRatio = tokenRatio(model);
      tokUnits = rateChars = 0;
      tokPoints = [];
      ratePoints = [];
      opts.tokRate.value = opts.liveTokRate.value = 0;
    },
    isCompleted: () => playCompleted,
    isFinished: () => finished,
    markFinished: () => {
      finished = true;
    },
  };
}
