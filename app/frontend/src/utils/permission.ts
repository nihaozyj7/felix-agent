/**
 * 权限三档与审批风险的唯一文案/口径来源(前端只消费后端下发的 permissionMode 与
 * tool_ask 事件里的 permissionReason 字符串,不做任何权限判定)。
 *
 * permissionReason 取值:
 *  - `critical:<具体原因>` 极危操作(格式化磁盘、清空系统目录等)
 *  - `shell`               任意命令执行(无操作系统隔离)
 *  - `external`            外部 MCP 工具(无操作系统隔离)
 *  - `outside`             写入工作区外
 *  - `outsideRead`         读取工作区外
 *  - `ask`                 询问模式逐次确认
 *  - `always`              该工具始终需要确认
 */

export type PermissionMode = 'ask' | 'auto' | 'yolo';

export interface PermissionModeInfo {
  value: PermissionMode;
  label: string;
  /** 一句话说明该档位的权限范围(设置界面按钮 title 与下方提示共用) */
  detail: string;
}

/** 三档口径:ask 工作区只读、auto 工作区读写、yolo 当前用户权限 */
export const PERMISSION_MODES: PermissionModeInfo[] = [
  {
    value: 'ask',
    label: '只读',
    detail: '默认只有工作区读取权限：工作区写入、命令、网页访问与 MCP 工具都需逐次确认；极危操作直接拒绝',
  },
  {
    value: 'auto',
    label: '工作区',
    detail: '拥有工作区读写权限：工作区内读写直接执行；工作区外写入、命令、网页访问与 MCP 工具仍需逐次确认；极危操作直接拒绝',
  },
  {
    value: 'yolo',
    label: 'YOLO',
    detail: '当前用户权限：命令和外部工具默认放行（无操作系统隔离）；极危操作仍需单次确认；写入工作区外始终需要确认',
  },
];

/** 当前档位的说明(未知值回退 ask,与后端归一化一致) */
export const permissionModeInfo = (mode: string | undefined): PermissionModeInfo =>
  PERMISSION_MODES.find((m) => m.value === mode) ?? PERMISSION_MODES[0];

export type PermissionRiskLevel = 'critical' | 'high' | 'notice' | 'info';

export interface PermissionRisk {
  level: PermissionRiskLevel;
  /** 风险等级/原因类别(卡片上的小标签) */
  label: string;
  /** 具体说明(为什么需要确认 / 危险在哪里) */
  detail: string;
}

/**
 * 把后端 permissionReason 解析成给用户看的风险描述。
 * 空值(旧后端/无原因)按普通确认处理;未知字符串原样展示,不吞掉信息。
 */
export function describePermissionReason(reason?: string): PermissionRisk {
  const r = (reason || '').trim();
  if (r.startsWith('critical:')) {
    const detail = r.slice('critical:'.length).trim();
    return { level: 'critical', label: '极危操作', detail: detail || '该操作可能造成不可恢复的数据或系统损坏' };
  }
  switch (r) {
    case 'critical':
      return { level: 'critical', label: '极危操作', detail: '该操作可能造成不可恢复的数据或系统损坏' };
    case 'shell':
      return {
        level: 'high',
        label: '高危 · 命令执行',
        detail: '命令以当前用户身份在本机运行，没有操作系统隔离；请确认其用途与后果',
      };
    case 'external':
      return {
        level: 'high',
        label: '高危 · 外部调用',
        detail: '网页访问或 MCP 调用可能发送本地数据，服务也可能在工作区外产生更改',
      };
    case 'outside':
      return {
        level: 'high',
        label: '高危 · 工作区外写入',
        detail: '目标路径在当前对话工作区之外，修改会落到工作区以外的文件上',
      };
    case 'outsideRead':
      return {
        level: 'info',
        label: '中危 · 工作区外读取',
        detail: '读取的路径在当前对话工作区之外（只读，不会修改文件）',
      };
    case 'ask':
      return { level: 'notice', label: '中危 · 写操作', detail: '该操作会修改文件或任务状态，请核对目标和内容' };
    case 'always':
      return { level: 'high', label: '始终确认', detail: '该工具每次调用都需要你确认' };
    case 'delivery':
      return { level: 'notice', label: '高危 · 交付操作', detail: 'Loop 验收通过前不允许交付，需你确认放行本次操作' };
    case '':
      return { level: 'notice', label: '需要确认', detail: '允许后本次调用继续执行' };
    default:
      return { level: 'notice', label: '需要确认', detail: r };
  }
}
