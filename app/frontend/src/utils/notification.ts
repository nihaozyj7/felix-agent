/**
 * 通知提示音:Web Audio API 合成,无需音频资源文件。
 *
 * 三类事件有各自不同的音高序列(便于听感上区分「需要决策 / 需要填写 / 已完成」):
 *   - auth:授权请求,低→高双音
 *   - form:问卷提问,高→低双音
 *   - done:任务完成,上行三连音
 *
 * 音色(波形、包络、音量)由用户在设置里选择的「通知声音」风格决定,见 SOUND_STYLES;
 * 整体响度另由设置项 notifyVolume(0~150%,100 为标准)缩放。
 *
 * 输出链:音符 → master(音量) → compressor(压限) → destination
 *   - master:按 notifyVolume 缩放,>100% 允许超过满量程;
 *   - compressor:阈值低、比率高、起音极快,把冲上去的峰值压平,
 *     于是「听起来更响」而不削波失真 —— 混在其他声音(音乐/视频)里也能听到。
 * AudioContext 惰性创建(首次播放时),失败静默忽略——提示音不应影响主流程。
 */

let ctx: AudioContext | null = null;
/** 主音量节点:所有音都经它输出,便于统一调整响度 */
let master: GainNode | null = null;
/** 压限器:提升可感知响度(把峰值压平,替代单纯放大导致削波) */
let compressor: DynamicsCompressorNode | null = null;

/** 通知声音风格(设置项 notifySoundStyle) */
export type SoundStyle = 'classic' | 'chime' | 'marimba' | 'bell' | 'soft';

/** 设置界面展示用的风格清单 */
export const SOUND_STYLES: { key: SoundStyle; label: string; desc: string }[] = [
  { key: 'classic', label: '经典', desc: '正弦波双音,干净清晰(默认)' },
  { key: 'chime', label: '和弦铃', desc: '余音更长的和弦感,偏柔' },
  { key: 'marimba', label: '木琴', desc: '三角波短促清脆,穿透力强' },
  { key: 'bell', label: '铃铛', desc: '长衰减叮声,适合安静环境' },
  { key: 'soft', label: '柔和', desc: '起音更缓、音量略低,不打扰' },
];

/** 音色参数:波形 / 单音音量 / 起音时长 / 衰减系数(>1 更长) */
interface Timbre {
  type: OscillatorType;
  gain: number;
  attack: number;
  decayScale: number;
}

/* 音量基准说明:旧实现单音 gain 约 0.15,实际听起来非常小声(相当于系统音量的 15%),
 * 现在按「用户系统音量给多少,提示音就用多少」的思路把单音 gain 提到 0.5~0.72,
 * 再经 master(0.95)输出,整体接近满量程;包络仍保留快速起音 + 指数衰减以避免爆音。 */
const TIMBRES: Record<SoundStyle, Timbre> = {
  classic: { type: 'sine', gain: 0.72, attack: 0.012, decayScale: 1 },
  chime: { type: 'sine', gain: 0.6, attack: 0.01, decayScale: 1.7 },
  marimba: { type: 'triangle', gain: 0.72, attack: 0.005, decayScale: 0.7 },
  bell: { type: 'sine', gain: 0.62, attack: 0.006, decayScale: 2.3 },
  soft: { type: 'triangle', gain: 0.5, attack: 0.035, decayScale: 1.35 },
};

const MASTER_GAIN = 0.95;

/** 设置项 notifyVolume 的合法范围(百分比) */
export const MIN_VOLUME = 0;
export const MAX_VOLUME = 150;
export const DEFAULT_VOLUME = 100;

/** 把设置里的音量百分比换算成 master 增益(100% → 0.95;150% → 1.425,由压限器接住不爆音) */
function volumeToGain(volume: number): number {
  const v = Number.isFinite(volume) ? Math.max(MIN_VOLUME, Math.min(MAX_VOLUME, volume)) : DEFAULT_VOLUME;
  return (MASTER_GAIN * v) / 100;
}

/** 音符:频率 Hz、起始偏移 s、时长 s */
interface Note {
  freq: number;
  at: number;
  dur: number;
}

function ensureCtx(): AudioContext | null {
  try {
    if (!ctx) {
      ctx = new AudioContext();
      master = ctx.createGain();
      master.gain.value = volumeToGain(DEFAULT_VOLUME);
      /* 压限器:阈值 -24dB、比率 8:1、起音 3ms —— 快速咬住峰值,
       * 让提示音的平均响度贴近满量程(混在其他声音里也听得出),而不削波。 */
      compressor = ctx.createDynamicsCompressor();
      compressor.threshold.value = -24;
      compressor.knee.value = 12;
      compressor.ratio.value = 8;
      compressor.attack.value = 0.003;
      compressor.release.value = 0.18;
      master.connect(compressor);
      compressor.connect(ctx.destination);
    }
    /* 浏览器策略:未交互创建的 context 处于 suspended,先恢复 */
    if (ctx.state === 'suspended') void ctx.resume();
    return ctx;
  } catch {
    return null;
  }
}

/** 播放单个音 */
function playTone(audio: AudioContext, out: GainNode, n: Note, t: Timbre) {
  const osc = audio.createOscillator();
  const g = audio.createGain();
  osc.type = t.type;
  osc.frequency.value = n.freq;
  const dur = n.dur * t.decayScale;
  const start = audio.currentTime + n.at;
  /* 音量包络:快速起音 → 保持满幅一小段 → 指数衰减,避免爆音与生硬截断。
   * 保持段(占时长的 45%)是关键:短促的「叮」在混音里极易被盖住,
   * 让声音在中段维持满幅,可感知响度显著提高。 */
  const holdEnd = start + Math.max(t.attack + 0.01, dur * 0.45);
  g.gain.setValueAtTime(0.0001, start);
  g.gain.linearRampToValueAtTime(t.gain, start + t.attack);
  g.gain.setValueAtTime(t.gain, holdEnd);
  g.gain.exponentialRampToValueAtTime(0.0001, start + dur);
  osc.connect(g).connect(out);
  osc.start(start);
  osc.stop(start + dur + 0.05);
}

/** 依次播放一组音(volume = 设置项 notifyVolume 的百分比) */
function playNotes(notes: Note[], style: SoundStyle, volume: number = DEFAULT_VOLUME) {
  const audio = ensureCtx();
  if (!audio || !master) return;
  const t = TIMBRES[style] ?? TIMBRES.classic;
  try {
    /* 每次播放前按最新设置应用音量(设置可能刚被改过) */
    master.gain.setValueAtTime(volumeToGain(volume), audio.currentTime);
    for (const n of notes) playTone(audio, master, n, t);
  } catch {
    /* 忽略:音频不可用(如无音频设备)时不影响主流程 */
  }
}

/* 三类事件的音高序列(风格只换音色,不改旋律) */
const AUTH_NOTES: Note[] = [
  { freq: 587, at: 0, dur: 0.14 },
  { freq: 880, at: 0.14, dur: 0.22 },
];
const FORM_NOTES: Note[] = [
  { freq: 784, at: 0, dur: 0.13 },
  { freq: 523, at: 0.13, dur: 0.22 },
];
const DONE_NOTES: Note[] = [
  { freq: 523, at: 0, dur: 0.12 },
  { freq: 659, at: 0.1, dur: 0.12 },
  { freq: 784, at: 0.2, dur: 0.3 },
];

/** 授权请求:低→高双音,提示需要决策 */
export function playAuthSound(style: SoundStyle = 'classic', volume: number = DEFAULT_VOLUME) {
  playNotes(AUTH_NOTES, style, volume);
}

/** 问卷提问:高→低双音,与授权音区分 */
export function playFormSound(style: SoundStyle = 'classic', volume: number = DEFAULT_VOLUME) {
  playNotes(FORM_NOTES, style, volume);
}

/** 任务完成:上行三连音,轻快收尾感 */
export function playDoneSound(style: SoundStyle = 'classic', volume: number = DEFAULT_VOLUME) {
  playNotes(DONE_NOTES, style, volume);
}

/** 试听:播放该风格的「完成」提示音 */
export function previewSound(style: SoundStyle, volume: number = DEFAULT_VOLUME) {
  playDoneSound(style, volume);
}
