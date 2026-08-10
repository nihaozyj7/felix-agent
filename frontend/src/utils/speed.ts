/**
 * AI 回复渲染速率历史(打字机播放速度)
 *
 * 原理:每次模型回复都会返回耗时(totalMs)与完整内容,据此计算该条回复的
 * 实际输出速度(字符/秒 = 正文+思考字符数 ÷ 耗时)。取「该模型最近 3 条回复」
 * 的平均速度,作为下一次 AI 回复气泡内文字逐字播放的速率——渲染节奏跟随
 * 模型真实输出速度,而非固定限速。
 *
 * 存储:localStorage(wrc-ai-speeds),按模型名分组,每条回复一个样本。
 */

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
    const raw = window.localStorage.getItem(KEY);
    if (!raw) return [];
    const arr = JSON.parse(raw);
    return Array.isArray(arr) ? (arr as SpeedSample[]) : [];
  } catch {
    return [];
  }
}

function save(samples: SpeedSample[]) {
  try {
    window.localStorage.setItem(KEY, JSON.stringify(samples));
  } catch {
    /* localStorage 满/不可用时忽略:播放回退兜底速率 */
  }
}

/** 记录一次回复的速度样本(字符数与耗时;ms<=0 或 chars<=0 忽略) */
export function recordSpeed(model: string, chars: number, ms: number): void {
  if (!model || chars <= 0 || ms <= 0) return;
  const samples = load();
  samples.push({ model, chars, ms, t: Date.now() });
  // 每模型只保留最近 MAX_PER_MODEL 条
  const seen: Record<string, number> = {};
  const filtered = samples
    .filter((s) => {
      seen[s.model] = (seen[s.model] || 0) + 1;
      return seen[s.model] <= MAX_PER_MODEL;
    })
    .sort((a, b) => b.t - a.t); // 新的在前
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
