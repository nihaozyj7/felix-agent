/**
 * 工作区路径相关的小工具(历史栏分组、顶栏工作区名、「转为永久对话」共用)。
 */

/** 路径最后一段(兼容 \ 与 /),作为项目名 */
export const baseNameOf = (p: string): string => {
  const parts = p.split(/[\\/]+/).filter(Boolean);
  return parts.length ? parts[parts.length - 1] : p;
};

/** 统一成「小写 + 反斜杠 + 去尾分隔符」,便于前缀比较(Windows 路径大小写不敏感) */
export const normPath = (p: string): string => p.trim().replace(/\//g, '\\').replace(/\\+$/, '').toLowerCase();

/** 是否「临时对话」的工作区:还没有工作区,或落在临时工作区根目录(%AppData%\Felix\workspace)下。
 *  与后端的分组/删除口径一致(root 前缀比较)。「转为永久对话」就是把它搬出这个根目录:
 *  搬出去之后就不再算临时对话,删除对话也不会再连带删掉那个文件夹。 */
export const isTempWorkspace = (ws: string, workspaceRoot?: string): boolean => {
  const w = (ws || '').trim();
  if (!w) return true;
  const root = workspaceRoot ? normPath(workspaceRoot) : '';
  if (!root) return false;
  const key = normPath(w);
  return key === root || key.startsWith(root + '\\');
};

/** 欢迎页与侧栏共用历史最新对话创建时间，同毫秒按规范路径稳定排序。 */
export const compareWorkspaceKeys = (a: string, b: string, times: Record<string, number>) =>
  (times[b] ?? 0) - (times[a] ?? 0) || a.localeCompare(b);
