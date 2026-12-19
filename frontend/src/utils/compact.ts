/**
 * 压缩运行态的共用文案/换算(CompactProgress、ContextPanel、StatusBar、ToolStep 共用)。
 * 这些词与秒数口径必须只有一份:同一段压缩在状态栏胶囊、过程浮层、上下文面板里显示的
 * 阶段与计时必须一致,别各写各的。
 */
import { compactRunSeconds } from './duration';

/** 压缩阶段 → 中文名(未知阶段回落「进行中」) */
export const COMPACT_PHASE_LABELS: Record<string, string> = {
  prepare: '准备',
  round: '整理中',
  read: '读取原文',
  chapter: '校验产物',
  finish: '完成',
};

/** 压缩阶段中文名;未知阶段返回「进行中」 */
export function compactPhaseText(phase: string): string {
  return COMPACT_PHASE_LABELS[phase] || '进行中';
}

export { compactRunSeconds };
