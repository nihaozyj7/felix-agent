/**
 * 工具参数摘要:把工具调用参数(JSON 字符串)折成**一行人类可读文本**,
 * 供工具行 / 工具组的单行摘要使用(点开才看完整参数与结果)。
 *
 * 规则:
 *  - 单个参数 → 直接给值(如 {"path":"a.go"} → `a.go`)
 *  - 多个参数 → 主参数给值,再跟最多 2 个次要参数 `k=v`
 *    (如 {"path":"a.go","offset":0} → `a.go`)
 *  - 次要键(offset/limit/timeout/purpose/impact 等执行细节)在有主参数时不展示
 *  - 解析失败 → 原文压缩空白
 *  - 超长 → 结尾省略号
 */

/** 主参数键(按语义优先级挑选一个作为摘要主体) */
const PRIMARY_KEYS = [
  'path',
  'file',
  'file_path',
  'dir',
  'pattern',
  'glob',
  'query',
  'url',
  'command',
  'prompt',
  'name',
  'text',
  'content',
  'skill',
  'tool',
  'key',
  'message',
  'id',
];

/** 执行细节键:有主参数时不进摘要(避免把一行摘要撑满) */
const QUIET_KEYS = new Set([
  'offset',
  'limit',
  'timeout',
  'encoding',
  'cwd',
  'purpose',
  'impact',
  'recursive',
  'replace_all',
  'count',
  'head',
  'tail',
  'max',
  'depth',
  'start_line',
  'end_line',
]);

function squeeze(s: string): string {
  return s.replace(/\s+/g, ' ').trim();
}

function fmtPair(k: string, v: unknown): string {
  if (Array.isArray(v)) return `${k}=[${v.length}]`;
  if (v === null || v === undefined) return `${k}=null`;
  if (typeof v === 'object') return `${k}={…}`;
  return `${k}=${squeeze(String(v))}`;
}

function fmtValue(v: unknown): string {
  if (Array.isArray(v)) return `[${v.length} 项]`;
  if (v === null || v === undefined) return '';
  if (typeof v === 'object') return '{…}';
  return squeeze(String(v));
}

/** 参数摘要(默认最长 48 字符) */
export function toolArgsSummary(args?: string, max = 48): string {
  if (!args) return '';
  const raw = args.trim();
  if (!raw || raw === '{}' || raw === '[]') return '';
  let text = '';
  const fail = () => raw.replace(/\s+/g, ' ');
  try {
    const obj = JSON.parse(raw) as unknown;
    if (obj && typeof obj === 'object' && !Array.isArray(obj)) {
      const entries = Object.entries(obj as Record<string, unknown>);
      if (entries.length === 0) return '';
      if (entries.length === 1) {
        const [k, v] = entries[0];
        text = typeof v === 'object' && v !== null ? fmtPair(k, v) : fmtValue(v);
      } else {
        const primary = entries.find(([k]) => PRIMARY_KEYS.includes(k));
        const extras = entries.filter(([k]) => k !== primary?.[0] && !QUIET_KEYS.has(k));
        const parts: string[] = [];
        if (primary) parts.push(fmtValue(primary[1]));
        parts.push(...extras.slice(0, 2).map(([k, v]) => fmtPair(k, v)));
        text = parts.filter(Boolean).join(' · ');
      }
    } else {
      text = fmtValue(obj);
    }
  } catch {
    text = fail();
  }
  if (!text) text = fail();
  return text.length > max ? `${text.slice(0, max)}…` : text;
}
