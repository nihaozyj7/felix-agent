/**
 * 工具调用参数 → 人类可读描述(主要消费方是工具条标题,折叠态的单行摘要另见 toolArgs.ts)。
 *
 * 展开区不再重复这段描述(标题已是同一句话),调用方目前只取 title 部分。
 *
 * 目标是把裸 JSON 变成一句能直接读的话:
 *   {"path":"src"}                       → 查看 `src` 目录结构
 *   {"path":"a.go","start_line":1}        → 读取 `a.go` 文件内容（从第 1 行起）
 *   {"pattern":"TODO","dir":"frontend"}   → 在 `frontend` 中搜索 TODO
 *
 * 句中已用到的参数不再重复列(否则路径会出现两遍),剩余参数按后端下发的中文标签
 * 逐条列出;多行或超长的值(文件正文、命令、正则等)降级为代码块,避免整行挤成一团。
 * 参数不是合法 JSON 对象时返回 null,由调用方回落到原始 JSON 展示。
 */

import { canonicalTool, toolArgLabel, toolLabel } from './toolNames';

/** 句子片段:code=true 的片段以行内代码样式渲染(路径、命令、正则等) */
export interface DescPart {
  t: string;
  code?: boolean;
}

/** 明细行:block=true 用代码块呈现(多行/超长值) */
export interface DescRow {
  label: string;
  value: string;
  block?: boolean;
}

export interface ToolCallDesc {
  /** 展开后的完整句子(带补充说明) */
  parts: DescPart[];
  /** 句中没提到的其余参数 */
  rows: DescRow[];
  /** 头部标题用的短句(工具调用栏展开后那一行,如「读取 a.go 文件」);空数组表示没有更好的说法 */
  title: DescPart[];
  /** 句中已表达的参数键(调用方据此剔除重复项) */
  used: string[];
}

function squeeze(s: string): string {
  return s.replace(/\s+/g, ' ').trim();
}

/** 任意 JSON 值 → 单行文本 */
function text(v: unknown): string {
  if (v === null || v === undefined) return '';
  if (typeof v === 'string') return v;
  if (Array.isArray(v)) return v.map(text).filter(Boolean).join(', ');
  if (typeof v === 'object') return JSON.stringify(v);
  return String(v);
}

/** 单行文本 + 截断 */
function clip(v: unknown, max = 120): string {
  const s = squeeze(text(v));
  return [...s].length > max ? `${[...s].slice(0, max).join('')}…` : s;
}

/** background 工具的动作文案 */
const BG_ACTIONS: Record<string, string> = {
  read: '读取后台输出',
  wait: '等待后台任务结束',
  kill: '终止后台任务',
};

/** desktop 工具的动作文案(未列出的一律走「操作桌面」) */
const DESKTOP_ACTIONS: Record<string, string> = {
  windows: '枚举桌面窗口',
  shot: '截取桌面画面',
  wait: '等待窗口出现或消失',
  click: '点击桌面坐标',
  drag: '拖拽',
  type: '输入文本',
  key: '发送按键',
  focus: '切换窗口焦点',
  launch: '启动程序',
  close: '关闭窗口',
};

/**
 * 生成工具调用的可读描述:
 *   - title:头部标题用的短句,如「读取 a.go 文件」「查看 src 目录」「修改 a.go 文件」
 *     (工具调用栏展开后,每条工具那一行的标题就是它)
 *   - parts:展开区里的完整句子(带行号等补充说明)
 *   - rows:句中没提到的其余参数
 * 返回 null 表示参数不可解析(或为空),调用方应回落到工具名与原始 JSON。
 */
export function describeToolCall(tool: string, args?: string): ToolCallDesc | null {
  const raw = (args || '').trim();
  if (!raw || raw === '{}' || raw === '[]') return null;
  let obj: Record<string, unknown>;
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
    obj = parsed as Record<string, unknown>;
  } catch {
    return null;
  }

  const parts: DescPart[] = [];
  const title: DescPart[] = [];
  const used = new Set<string>();
  const add = (t: string, code = false): void => {
    if (t) parts.push(code ? { t, code: true } : { t });
  };
  /* 头部短句:只保留「动作 + 对象」,句子里的补充说明(行号、方位词、坐标等)留在展开区 */
  const T = (t: string, code = false): void => {
    if (t) title.push(code ? { t, code: true } : { t });
  };
  const use = (...keys: string[]): void => {
    for (const k of keys) used.add(k);
  };
  const get = (k: string): unknown => obj[k];

  // 命令执行工具的名字随本机 shell 变化(pwsh/powershell/cmd/sh),统一归一化到
  // run_command 后再匹配下面的分支
  switch (canonicalTool(tool)) {
    case 'ls':
      add('查看');
      add(clip(get('path') || '.', 80), true);
      add('目录结构');
      T('查看');
      T(clip(get('path') || '.', 50), true);
      T('目录');
      use('path');
      break;

    case 'read': {
      add('读取');
      add(clip(get('path'), 80), true);
      add('文件内容');
      const s = get('start_line');
      const e = get('end_line');
      if (s !== undefined || e !== undefined) {
        if (s !== undefined && e !== undefined) add(`（第 ${s}–${e} 行）`);
        else if (s !== undefined) add(`（从第 ${s} 行起）`);
        else add(`（读到第 ${e} 行）`);
      }
      T('读取');
      T(clip(get('path'), 50), true);
      T('文件');
      use('path', 'start_line', 'end_line');
      break;
    }

    case 'write':
      add('写入');
      add(clip(get('path'), 80), true);
      T('写入');
      T(clip(get('path'), 50), true);
      T('文件');
      use('path');
      break;

    case 'edit':
      add('修改');
      add(clip(get('path'), 80), true);
      T('修改');
      T(clip(get('path'), 50), true);
      T('文件');
      use('path');
      break;

    case 'glob': {
      const dir = get('dir');
      add('在');
      add(clip(dir || '工作区', 60), true);
      add('中按');
      add(clip(get('pattern'), 80), true);
      add('查找文件');
      T('查找');
      T(clip(get('pattern'), 50), true);
      T('文件');
      use('dir', 'pattern');
      break;
    }

    case 'grep': {
      const dir = get('dir');
      add('在');
      add(clip(dir || '工作区', 60), true);
      add('中搜索');
      add(clip(get('pattern'), 80), true);
      T('搜索');
      T(clip(get('pattern'), 50), true);
      T('文本');
      use('dir', 'pattern');
      break;
    }

    case 'run_command': {
      const cmd = text(get('command'));
      if (cmd.includes('\n')) {
        add('执行多行命令（内容见下）');
        T('执行多行命令');
      } else {
        add('执行命令');
        add(clip(cmd, 100), true);
        T('执行命令');
        T(clip(cmd, 60), true);
      }
      use('command');
      break;
    }

    case 'view_image':
      add('查看图片');
      add(clip(get('path'), 80), true);
      T('查看图片');
      T(clip(get('path'), 50), true);
      use('path');
      break;

    case 'view_video': {
      const p = get('path');
      const imgs = get('images');
      if (p) {
        add('观看视频');
        add(clip(p, 80), true);
        T('观看视频');
        T(clip(p, 50), true);
        use('path');
      } else if (Array.isArray(imgs) && imgs.length) {
        add(`观看 ${imgs.length} 张连续图片帧`);
        T(`观看 ${imgs.length} 张图片帧`);
        use('images');
      } else {
        add('观看视频');
        T('观看视频');
      }
      break;
    }

    case 'web_fetch':
      add('抓取网页');
      add(clip(get('url'), 100), true);
      T('抓取网页');
      T(clip(get('url'), 60), true);
      use('url');
      break;

    case 'screenshot': {
      const url = get('url');
      const path = get('path');
      if (url) {
        add('截取页面');
        add(clip(url, 100), true);
        T('截取页面');
        T(clip(url, 60), true);
        use('url');
      } else if (path) {
        add('截取本地页面');
        add(clip(path, 80), true);
        T('截取本地页面');
        T(clip(path, 50), true);
        use('path');
      } else if (get('html')) {
        add('截取内联 HTML 页面');
        T('截取内联页面');
      } else {
        add('页面截图');
        T('页面截图');
      }
      break;
    }

    case 'memory': {
      const scope = get('scope');
      const global = scope === 'global';
      const action = text(get('action'));
      if (action === 'remove') {
        add(global ? '忘记一条全局记忆' : '忘记一条工作区记忆');
        const kw = get('keyword');
        if (kw) {
          add('：');
          add(clip(kw, 40), true);
          use('keyword');
        }
      } else {
        add(global ? '记住一条全局记忆' : '记住一条工作区记忆');
        const note = get('note');
        if (note) {
          add('：');
          add(clip(note, 60));
          use('note');
        }
      }
      if (action === 'remove') {
        T(global ? '忘记全局记忆' : '忘记工作区记忆');
        const tk = get('keyword');
        if (tk) {
          T('：');
          T(clip(tk, 30), true);
        }
      } else {
        T(global ? '记住全局记忆' : '记住工作区记忆');
        const tn = get('note');
        if (tn) {
          T('：');
          T(clip(tn, 40));
        }
      }
      use('action', 'scope');
      break;
    }

    case 'use_skill':
      add('加载技能');
      add(clip(get('skill'), 40), true);
      T('加载技能');
      T(clip(get('skill'), 40), true);
      use('skill');
      break;

    case 'show_files': {
      const files = get('files');
      const n = Array.isArray(files) ? files.length : 0;
      add(n ? `展示 ${n} 个文件` : '展示文件');
      T(n ? `展示 ${n} 个文件` : '展示文件');
      use('files');
      break;
    }

    case 'ask_user':
      add('向你提问');
      T('向你提问');
      break;

    case 'background': {
      const action = text(get('action'));
      add(BG_ACTIONS[action] || '后台任务');
      const id = get('task_id');
      T(BG_ACTIONS[action] || '后台任务');
      if (id) {
        add(' ');
        add(clip(id, 40), true);
        T(' ');
        T(clip(id, 40), true);
        use('task_id');
      }
      use('action');
      break;
    }

    case 'desktop': {
      const action = text(get('action'));
      if (action === 'launch') {
        add('启动程序');
        add(clip(get('path'), 80), true);
        use('path');
      } else if (action === 'type') {
        add('输入文本');
        add(clip(get('text'), 60), true);
        use('text');
      } else if (action === 'key') {
        add('发送按键');
        add(clip(get('keys'), 40), true);
        use('keys');
      } else if (action === 'click' || action === 'drag') {
        add(DESKTOP_ACTIONS[action]);
        add(`（${get('x') ?? 0}, ${get('y') ?? 0}）`);
        if (action === 'drag') add(` → （${get('to_x') ?? 0}, ${get('to_y') ?? 0}）`);
        use('x', 'y', 'to_x', 'to_y');
      } else {
        add(DESKTOP_ACTIONS[action] || '操作桌面');
      }
      /* 标题只要「动作 + 对象」,坐标与按键序列这类细节留给展开区 */
      if (action === 'launch') {
        T('启动程序');
        T(clip(get('path'), 50), true);
      } else if (action === 'type') {
        T('输入文本');
        T(clip(get('text'), 40), true);
      } else if (action === 'key') {
        T('发送按键');
        T(clip(get('keys'), 30), true);
      } else {
        T(DESKTOP_ACTIONS[action] || '操作桌面');
      }
      use('action');
      break;
    }

    default: {
      // MCP 工具(mcp__server__tool):「调用 服务 / 工具：<主参数>」
      const label = toolLabel(tool);
      add('调用');
      add(label, true);
      T('调用');
      T(label, true);
      const mainKey = ['query', 'q', 'url', 'path', 'text', 'input', 'prompt', 'title'].find(
        (k) => typeof obj[k] === 'string' && (obj[k] as string).trim()
      );
      if (mainKey) {
        add('：');
        add(clip(obj[mainKey], 80), true);
        T('：');
        T(clip(obj[mainKey], 60), true);
        use(mainKey);
      }
      break;
    }
  }

  // 句中没用到的参数按中文标签逐条列出(空值、false 视为噪音)
  const rows: DescRow[] = [];
  for (const [k, v] of Object.entries(obj)) {
    if (used.has(k)) continue;
    if (v === null || v === undefined || v === '' || v === false) continue;
    if (Array.isArray(v) && v.length === 0) continue;
    const t = text(v);
    if (!t.trim()) continue;
    const block = t.includes('\n') || [...t].length > 160;
    rows.push({ label: toolArgLabel(tool, k), value: block ? t : clip(t, 160), block });
  }

  return { title, parts, rows, used: [...used] };
}
