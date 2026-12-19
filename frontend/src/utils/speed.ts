/**
 * AI 回复渲染速率历史(打字机播放速度)
 *
 * 原理:每次模型回复都会返回耗时(totalMs)与完整内容,据此计算该条回复的
 * 实际输出速度(字符/秒 = 正文+思考字符数 ÷ 耗时)。取「该模型最近 3 条回复」
 * 的平均速度,作为下一次 AI 回复气泡内文字逐字播放的速率——渲染节奏跟随
 * 模型真实输出速度,而非固定限速。
 *
 * 存储:UI 状态存储(wrc-ai-speeds,后端 %AppData%\Felix\uistate\),按模型名分组,每条回复一个样本。
 */

import { getItem, removeItem, setItem } from './uiStore';

export const SPEED_FALLBACK = 100; // 无历史时的兜底速率(字符/秒)

interface SpeedSample {
  model: string;
  chars: number;
  ms: number;
  t: number; // 记录时间戳
}

const KEY = 'wrc-ai-speeds';
const MAX_PER_MODEL = 10; // 每模型保留样本上限(取最近 3 条足够,多留作缓冲)
const AVG_COUNT = 3; // 取最近几条平均

function load(): SpeedSample[] {
  try {
    const raw = getItem(KEY);
    if (!raw) return [];
    const arr = JSON.parse(raw);
    return Array.isArray(arr) ? (arr as SpeedSample[]) : [];
  } catch {
    return [];
  }
}

function save(samples: SpeedSample[]) {
  try {
    setItem(KEY, JSON.stringify(samples));
  } catch {
    /* 存储不可用时忽略:播放回退兜底速率 */
  }
}

/** 记录一次回复的速度样本(字符数与耗时;ms<=0 或 chars<=0 忽略) */
export function recordSpeed(model: string, chars: number, ms: number): void {
  if (!model || chars <= 0 || ms <= 0) return;
  const samples = load();
  // 新样本放最前:同一毫秒内(时间戳相同)稳定排序时也能保证它排在同时间旧样本之前
  samples.unshift({ model, chars, ms, t: Date.now() });
  // 每模型只保留 MAX_PER_MODEL 条:必须先按时间倒序再过滤——之前先过滤时,
  // 已存数组是「新的在前」,新样本追加在末尾恰好是第 11 条被丢掉,历史从此不再更新。
  const seen: Record<string, number> = {};
  const filtered = samples
    .sort((a, b) => b.t - a.t)
    .filter((s) => {
      seen[s.model] = (seen[s.model] || 0) + 1;
      return seen[s.model] <= MAX_PER_MODEL;
    });
  save(filtered);
}

/** 取该模型最近 AVG_COUNT 条回复的平均速度(字符/秒);无历史返回兜底速率 */
export function avgSpeed(model: string): number {
  const samples = load()
    .filter((s) => s.model === model)
    .sort((a, b) => b.t - a.t)
    .slice(0, AVG_COUNT);
  if (samples.length === 0) return SPEED_FALLBACK;
  let totalChars = 0;
  let totalMs = 0;
  for (const s of samples) {
    totalChars += s.chars;
    totalMs += s.ms;
  }
  if (totalMs <= 0) return SPEED_FALLBACK;
  const rate = (totalChars / totalMs) * 1000; // 字符/秒
  // 钳制到合理区间:过快(>2000)或过慢(<5)都回退,避免播放异常
  if (rate < 5 || rate > 2000) return SPEED_FALLBACK;
  return Math.round(rate);
}

/* ---------- 输出速度的 token 换算(实时速度的分子) ----------
 *
 * 流式过程中拿不到真实 usage(OpenAI 兼容接口只在请求结束时返回),分子只能估。
 * 而「token 与字数之间没有固定关系」:同一段字,不同模型的分词器能差两三倍;
 * 中文正文、英文代码、JSON 工具参数的比例又各不相同。写死一个比例(曾经是
 * 「中文 0.6 token/字、其它 0.3 token/字符」)必然偏,实测跑出来的读数与真实
 * 速率差两三倍 —— 用户直接看出「差距很大」。
 *
 * 现在的做法把「测」与「换」拆开:
 *  ① 单位测量:流式里只数**字符单位**(中文等全角 1 单位、其余 0.5 单位)。
 *     这是可以直接测量、且与分词器无关的量,同一段文本永远是同一个值。
 *  ② 比例换算:token = 单位 × 该模型的「每单位 token 数」。这个比例是**持久化配置项**
 *     (%AppData%\Felix\uistate\ 的 wrc-token-ratio,按模型名分组),每轮请求结束时
 *     用**这一轮**的真实 usage.completionTokens ÷ 本轮单位量更新它。于是:
 *       - 流式中的第一次预估用的就是这个模型已经学到过的比例,不是写死的常数;
 *       - 一个模型跑过几次之后,读数与真实速率的偏差收敛到 10% 以内;
 *       - 请求结束那一刻再用真实 completionTokens 定稿,读数是准的。
 *
 * 校准必须**逐轮配对**:真实 completionTokens 只覆盖它自己那一轮请求,拿它去除
 * 「整轮(工具循环可能十几次请求)累计的估算量」会把比例压成 1/N,之后所有读数都差
 * N 倍 —— 那是旧实现最严重的一处错误(learning 只发生在整轮收尾时)。
 */

/** 换算比例的持久化键:按模型名分组存 { 模型: { r: 每单位 token 数, n: 样本数, t: 时间 } } */
const RATIO_KEY = 'wrc-token-ratio';
/** 没有历史时的中性兜底:相当于「中文 0.6 token/字、英文 0.3 token/字符」 */
export const DEFAULT_TOKENS_PER_UNIT = 0.6;
/** 最多记住多少个模型的比例(uistate 是一键整存,列表不能无限长) */
const RATIO_MAX_MODELS = 24;
/** 学习率:每次新样本最多吸收 35%(样本少时按 1/(n+1) 更信新样本,见 learnTokenRatio) */
const RATIO_EMA_ALPHA = 0.35;
/** 本轮单位量低于该值不采信:只有几个字的请求,比例噪声能到十倍 */
const RATIO_MIN_UNITS = 40;
/** 比例的合理区间,超出视为异常样本(如 usage 缺失/为 0 被算成极小值) */
const RATIO_MIN = 0.1;
const RATIO_MAX = 3;
/** 旧版(与真实 usage 配对错误)的校准表键名:数据不可信,首次加载时删掉 */
const LEGACY_CALIB_KEY = 'wrc-token-calib';

/** 一段文本的「字符单位」:全角字符(中文/日文/全角标点)记 1,其余记 0.5 */
export function outputUnits(text: string): number {
  if (!text) return 0;
  let cjk = 0;
  let other = 0;
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) > 0x2e7f) cjk++;
    else other++;
  }
  return cjk + other * 0.5;
}

/** 工具参数增量只有长度(没有内容):参数以 ASCII/JSON 为主,全按半单位算 */
export function argUnits(chars: number): number {
  return chars > 0 ? chars * 0.5 : 0;
}

interface RatioEntry {
  r: number; // 每单位 token 数
  n: number; // 已积累的样本数
  t: number; // 最近更新时间
}

function loadRatios(): Record<string, RatioEntry> {
  try {
    const raw = getItem(RATIO_KEY);
    if (!raw) return {};
    const obj = JSON.parse(raw);
    return obj && typeof obj === 'object' ? (obj as Record<string, RatioEntry>) : {};
  } catch {
    return {};
  }
}

function saveRatios(all: Record<string, RatioEntry>) {
  try {
    /* 只保留最近更新的 RATIO_MAX_MODELS 个模型 */
    const keys = Object.keys(all).sort((a, b) => (all[b].t || 0) - (all[a].t || 0)).slice(0, RATIO_MAX_MODELS);
    const trimmed: Record<string, RatioEntry> = {};
    for (const k of keys) trimmed[k] = all[k];
    setItem(RATIO_KEY, JSON.stringify(trimmed));
  } catch {
    /* 存储不可用:比例回退默认值,读数仍可用(只是没那么准) */
  }
}

/** 该模型当前的「每单位 token 数」;没有历史返回默认比例 */
export function tokenRatio(model: string): number {
  if (!model) return DEFAULT_TOKENS_PER_UNIT;
  const entry = loadRatios()[model];
  const r = entry?.r ?? 0;
  if (!Number.isFinite(r) || r < RATIO_MIN || r > RATIO_MAX) return DEFAULT_TOKENS_PER_UNIT;
  return r;
}

/**
 * 用一轮请求的真实产出更新该模型的换算比例,返回新比例。
 *
 * 配对口径(改这里之前先读上面那段注释):tokens 必须是**这一轮请求**的
 * usage.completionTokens,units 必须是**这一轮请求**累计的字符单位 —— 两者覆盖的
 * 输出完全一致(思考 + 正文 + 工具参数)。跨轮累计会让比例整体偏小 N 倍。
 *
 * 样本量不足/数值异常时不更新,原样返回当前比例。
 */
export function learnTokenRatio(model: string, tokens: number, units: number): number {
  if (!model) return DEFAULT_TOKENS_PER_UNIT;
  const all = loadRatios();
  const entry = all[model];
  const cur = tokenRatio(model);
  if (!(tokens > 0) || !(units >= RATIO_MIN_UNITS)) return cur;
  const sample = tokens / units;
  if (!Number.isFinite(sample) || sample < RATIO_MIN || sample > RATIO_MAX) return cur;
  const n = entry?.n ?? 0;
  /* 样本数少时更信新样本(n=0 直接取样本值),之后逐步收敛到固定学习率 */
  const w = entry ? Math.max(RATIO_EMA_ALPHA, 1 / (n + 1)) : 1;
  const next = entry ? cur + (sample - cur) * w : sample;
  all[model] = { r: next, n: n + 1, t: Date.now() };
  saveRatios(all);
  return next;
}

/** token 速率文本(全应用唯一口径,气泡右下角与状态行共用):整数 + t/s;<=0 返回空串 */
export function fmtTokRate(r: number): string {
  return Number.isFinite(r) && r > 0 ? `${Math.max(1, Math.round(r))} t/s` : '';
}

/** 整轮平均输出速率(token/秒)= completionTokens ÷ 耗时秒;缺数据返回 0 */
export function avgTokRate(tokens: number, ms: number): number {
  return tokens > 0 && ms > 0 && Number.isFinite(tokens) && Number.isFinite(ms) ? tokens / (ms / 1000) : 0;
}

/** 清掉旧版校准表(它与真实 usage 的配对是错的,留着只会让读数继续偏)。幂等。 */
let legacyDropped = false;
export function dropLegacyTokenCalibration(): void {
  if (legacyDropped) return;
  legacyDropped = true;
  try {
    removeItem(LEGACY_CALIB_KEY);
  } catch {
    /* 忽略 */
  }
}
