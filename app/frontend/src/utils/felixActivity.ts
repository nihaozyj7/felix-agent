import { COMPACT_TOOL, runningSegment, SHOW_FILES_TOOL } from '../streamModel';
import type { ChatMessage } from '../types';
import { canonicalTool } from './toolNames';
import ask from '../assets/felix-ask.webp';
import search from '../assets/felix-search.webp';
import notes from '../assets/felix-notes.webp';
import pack from '../assets/felix-pack.webp';
import team from '../assets/felix-team.webp';
import think from '../assets/avatar-think.webp';
import typing from '../assets/avatar-type.webp';
import laptop from '../assets/avatar-laptop.webp';
import done from '../assets/avatar-done.webp';
import error from '../assets/avatar-err.webp';

export type FelixActivity = { face: string; label: string };
export const idleFace = laptop;

// 气泡上的趴姿与返回按钮共用活动判断。按精灵表行序：日常、思考、敲键盘、阅读、查找、协同、询问、完成、中断。
const peekFrames = new Map<string, number>([
  [laptop, 0], [think, 1], [typing, 2], [notes, 3], [pack, 3], [search, 4], [team, 5], [ask, 6], [done, 7], [error, 8],
]);
export function peekFrame(activity: FelixActivity | null) {
  return peekFrames.get(activity?.face ?? idleFace) ?? 0;
}
export const returnToLatest = { face: idleFace, label: '回到底部' };

/** 先看真实执行段，播放追赶时才用视图补上还没播完的正文。 */
export function felixActivity(msg: ChatMessage, waiting?: 'approval' | 'form' | null) {
  if (waiting) return { face: ask, label: waiting === 'approval' ? '等你确认' : '等你填写' };
  const active = runningSegment(msg.segments ?? []) ?? runningSegment(msg.view ?? []);
  if (!active) return { face: laptop, label: msg.segments?.length ? '等待响应' : '准备中' };
  if (active.type === 'text') return { face: typing, label: '正在回复' };
  if (active.type === 'think') return { face: think, label: '正在思考' };
  if (active.tool.startsWith('agent_')) return { face: team, label: active.tool === 'agent_wait' ? '等待协同' : '正在协同' };
  switch (canonicalTool(active.tool)) {
    case COMPACT_TOOL: return { face: pack, label: '压缩上下文' };
    case SHOW_FILES_TOOL: return { face: pack, label: '整理交付文件' };
    case 'loop_verify': return { face: search, label: '检查结果' };
    case 'run_command': return { face: typing, label: '执行命令' };
    case 'grep': case 'ls': return { face: search, label: '查找文件' };
    case 'view_image': case 'ocr': return { face: search, label: '查看图片' };
    case 'web_fetch': case 'mcp__deepseek__search': return { face: search, label: '查阅资料' };
    case 'read': case 'use_skill': return { face: notes, label: '正在阅读' };
    case 'memory': return { face: notes, label: '整理记忆' };
    case 'plan': return { face: notes, label: '整理计划' };
    case 'edit': case 'write': return { face: typing, label: '编辑文件' };
    case 'mcp__draw__draw': return { face: notes, label: '正在绘图' };
    default: return { face: typing, label: '执行工具' };
  }
}

/** 只陈述本轮回复的结果，不把结束生成等同于任务验收成功。 */
export function felixResult(msg: ChatMessage) {
  if (msg.interrupt?.kind === 'stopped') return { face: think, label: '已停止' };
  if (msg.interrupt) return { face: error, label: '回复中断' };
  const files = msg.segments?.some(s => s.type === 'tool' && s.tool === SHOW_FILES_TOOL && s.status === 'done' && s.attachments?.length);
  return { face: done, label: files ? '文件已就绪' : '回复完成' };
}
