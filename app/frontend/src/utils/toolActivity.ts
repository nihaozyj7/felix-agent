import type { Seg } from '../types';
import { toolArgsSummary } from './toolArgs';
import { oneLine } from './format';

type Tool = Extract<Seg, { type: 'tool' }>;
const fileTools = new Set(['read', 'edit', 'write', 'view_image', 'ocr']);
const lines = (v: string) => v ? v.replace(/\n$/, '').split('\n').length : 0;

/** 实时列表仅缩短常见动作，悬浮和详情仍用宿主下发的完整名称。 */
function shortAction(label: string) {
  if (label === '列出目录') return '浏览';
  if (label === '读图') return '查看';
  return label.replace(/^(读取|编辑|写入|搜索|执行|等待)(文件|文本|命令|协同 agent)$/, '$1');
}

/** 活动行只显示可确认的对象与结果；流式参数不完整时不展示 JSON 片段。 */
export function toolActivity(s: Tool, label: string) {
  let target = '', hint = '', meta = '';
  let diff: { added: string; removed: string } | undefined;
  let pending = !s.args && s.status === 'running';
  try {
    const a = JSON.parse(s.args || '{}') ?? {};
    const file = fileTools.has(s.tool);
    const agents = Array.isArray(a.agents) ? a.agents.join(', ') : undefined;
    const main = file ? a.path ?? s.previewPath : s.tool === 'ls' ? a.filter || a.path || (pending ? '' : '.')
      : a.command ?? a.pattern ?? a.query ?? a.url ?? a.agent ?? agents ?? a.task_id ?? a.skill ?? a.path;
    hint = typeof main === 'string' ? main : file ? '' : toolArgsSummary(s.args, 120);
    target = file ? hint.split(/[\\/]/).pop() || hint : oneLine(hint);
    if (s.tool === 'read' && (a.start_line || a.end_line)) meta = `${a.start_line || 1}–${a.end_line || '末尾'} 行`;
    if (s.status === 'done') {
      const result = s.result || '';
      if (s.tool === 'edit') {
        const change = result.match(/已替换 (\d+) 处(?: \(行变更 \+(\d+) -(\d+)\))?/);
        if (change?.[2]) diff = { added: change[2], removed: change[3] };
        else if (change) meta = `${change[1]} 处替换`;
      } else if (s.tool === 'write' && typeof a.content === 'string') meta = `写入 ${lines(a.content)} 行`;
      else if (s.tool === 'grep') meta = result.match(/共 (\d+ 条匹配)/)?.[1] || '';
      else if (s.tool === 'ls') meta = result.match(/共 (\d+ 项)/)?.[1] || '';
      else if (s.tool === 'view_image') meta = result.match(/原图 (\d+x\d+)/)?.[1].replace('x', ' × ') || '';
      else if (s.tool === 'read') {
        const text = result.replace(/^version=[\da-f]+\r?\n/, '');
        const range = text.match(/^\(行号区间 (\d+)-(\d+)/);
        if (range) meta = `${range[1]}–${range[2]} 行`;
        else if (text.startsWith('【读取结果未变化】')) meta = '未变化';
        else if (!meta && text && !s.resultPath && !text.includes('本页已截断')) meta = `${lines(text)} 行`;
      }
    }
  } catch { pending = s.status === 'running'; }
  const status = s.status === 'error' ? '失败' : s.status === 'denied' ? '已拒绝' : s.status === 'interrupted' ? '已中断' : '';
  return { label, name: shortAction(label), target, hint, meta, diff, status, pending };
}
