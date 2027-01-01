import { COMPACT_TOOL, runningSegment } from '../streamModel';
import type { Seg } from '../types';
import ask from '../assets/felix-ask.webp';
import search from '../assets/felix-search.webp';
import notes from '../assets/felix-notes.webp';
import pack from '../assets/felix-pack.webp';
import team from '../assets/felix-team.webp';
import think from '../assets/avatar-think.webp';
import typing from '../assets/avatar-type.webp';

/** 头像和回到最新回复的入口共用状态。工具只查活动段，不把上一轮已完成的动作带过来。 */
export function felixActivity(segments: Seg[], waiting?: 'approval' | 'form' | null) {
  if (waiting) return { face: ask, label: waiting === 'approval' ? '等你确认' : '等你填写' };
  const active = runningSegment(segments);
  if (active?.type !== 'tool') {
    if (active?.type === 'text') return { face: typing, label: '正在回复' };
    return { face: think, label: active ? '正在思考' : '等待响应' };
  }
  if (active.tool.startsWith('agent_')) return { face: team, label: active.tool === 'agent_wait' ? '等待协同' : '正在协同' };
  switch (active.tool) {
    case COMPACT_TOOL: return { face: pack, label: '压缩上下文' };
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
