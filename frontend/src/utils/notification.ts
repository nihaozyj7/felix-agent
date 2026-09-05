/**
 * 通知提示音:Web Audio API 合成,无需音频资源文件。
 * 三种事件三种音色:授权请求(低-高双音)、问卷提问(高-低双音)、任务完成(上行三连音)。
 * AudioContext 惰性创建(首次播放时),失败静默忽略——提示音不应影响主流程。
 */

let ctx: AudioContext | null = null;

/** 播放单个音:频率 Hz、起始偏移 s、时长 s、波形、音量 0-1 */
function playTone(
  audio: AudioContext,
  freq: number,
  startAt: number,
  dur: number,
  type: OscillatorType,
  gain: number
) {
  const osc = audio.createOscillator();
  const g = audio.createGain();
  osc.type = type;
  osc.frequency.value = freq;
  /* 音量包络:快速起音 → 指数衰减,避免爆音与生硬截断 */
  g.gain.setValueAtTime(0, audio.currentTime + startAt);
  g.gain.linearRampToValueAtTime(gain, audio.currentTime + startAt + 0.015);
  g.gain.exponentialRampToValueAtTime(0.0001, audio.currentTime + startAt + dur);
  osc.connect(g).connect(audio.destination);
  osc.start(audio.currentTime + startAt);
  osc.stop(audio.currentTime + startAt + dur + 0.05);
}

/** 依次播放一组音 */
function playNotes(notes: { freq: number; at: number; dur: number; type: OscillatorType; gain: number }[]) {
  try {
    if (!ctx) ctx = new AudioContext();
    /* 浏览器策略:未交互创建的 context 处于 suspended,先恢复 */
    if (ctx.state === 'suspended') void ctx.resume();
    for (const n of notes) playTone(ctx, n.freq, n.at, n.dur, n.type, n.gain);
  } catch {
    /* 忽略:音频不可用(如无音频设备)时不影响主流程 */
  }
}

/** 授权请求:双音"叮-咚"(低→高),提示需要决策 */
export function playAuthSound() {
  playNotes([
    { freq: 587, at: 0, dur: 0.14, type: 'sine', gain: 0.16 },
    { freq: 880, at: 0.14, dur: 0.2, type: 'sine', gain: 0.16 },
  ]);
}

/** 问卷提问:高-低双音,音色更柔和(triangle),与授权音区分 */
export function playFormSound() {
  playNotes([
    { freq: 784, at: 0, dur: 0.13, type: 'triangle', gain: 0.18 },
    { freq: 523, at: 0.13, dur: 0.2, type: 'triangle', gain: 0.18 },
  ]);
}

/** 任务完成:上行三连音(C5-E5-G5),轻快收尾感 */
export function playDoneSound() {
  playNotes([
    { freq: 523, at: 0, dur: 0.12, type: 'sine', gain: 0.15 },
    { freq: 659, at: 0.1, dur: 0.12, type: 'sine', gain: 0.15 },
    { freq: 784, at: 0.2, dur: 0.26, type: 'sine', gain: 0.15 },
  ]);
}
