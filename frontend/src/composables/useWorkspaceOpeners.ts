import { computed, ref } from 'vue';
import { useLocalStorage } from './useLocalStorage';
import type { Conversation } from '../types';
import type { WailsWorkspaceOpener } from '../wails.d';

/**
 * 打开工作区(从 App.vue 抽出):
 *
 * - 可选方式列表由 Go 端探测本机环境后返回,首次展开才请求并缓存
 * - 上次使用的打开方式记忆在 UI 状态存储(`wrc-workspace-opener`,后端 %AppData%\Felix\uistate\)
 * - 打开成功后把 Go 端懒创建的工作区路径回填到对话上
 */

const OPEN_WORKSPACE_OPENER_KEY = 'wrc-workspace-opener';

export interface UseWorkspaceOpenersOptions {
  /** 当前对话(读 id / workspace) */
  active: () => Conversation | null | undefined;
  /** 轻提示 */
  onNotify: (msg: string) => void;
  /** 打开成功:回填工作区路径 */
  onWorkspaceOpened: (convId: string, path: string) => void;
}

export function useWorkspaceOpeners(opts: UseWorkspaceOpenersOptions) {
  /** 状态栏点击工作区 → 资源管理器打开 */
  const openWorkspaceInExplorer = () => {
    const go = window.go;
    const conv = opts.active();
    if (!go?.main?.App?.OpenWorkspaceInExplorer || !conv?.workspace) return;
    go.main.App.OpenWorkspaceInExplorer(conv.id).catch(() => undefined);
  };

  /** 可用方式列表:null = 尚未探测 */
  const workspaceOpeners = ref<WailsWorkspaceOpener[] | null>(null);

  /** 系统资源管理器(恒可用,作为兜底与默认项) */
  const explorerOpener = (): WailsWorkspaceOpener => ({ id: 'explorer', name: '资源管理器', kind: 'explorer' });

  /** 上次使用的打开方式:记忆在 UI 状态存储,下拉选中后即替换显示 */
  const [pickedOpener, setPickedOpener] = useLocalStorage<WailsWorkspaceOpener | null>(OPEN_WORKSPACE_OPENER_KEY, null);

  /**
   * 实际生效的打开方式:
   * 尚未检测完本机环境时用记忆值(没有就用资源管理器);
   * 检测完成后若记忆的程序已卸载,自动回退到列表首项(资源管理器)。
   */
  const activeOpener = computed<WailsWorkspaceOpener>(() => {
    const list = workspaceOpeners.value;
    const cur = pickedOpener.value;
    if (!list) return cur ?? explorerOpener();
    const hit = cur ? list.find((o) => o.id === cur.id) : undefined;
    return hit ?? list[0] ?? explorerOpener();
  });

  const loadWorkspaceOpeners = async () => {
    if (workspaceOpeners.value) return;
    const go = window.go;
    if (!go?.main?.App?.ListWorkspaceOpeners) {
      workspaceOpeners.value = [];
      return;
    }
    try {
      workspaceOpeners.value = await go.main.App.ListWorkspaceOpeners();
    } catch {
      workspaceOpeners.value = [];
    }
    // 记忆的程序可能已被卸载:清掉记忆,让 activeOpener 回退到资源管理器
    const cur = pickedOpener.value;
    if (cur && workspaceOpeners.value.some((o) => o.id === cur.id) === false) setPickedOpener(null);
  };

  /**
   * 用指定方式(资源管理器 / 本机 IDE)打开当前对话工作区。
   * 对话没有工作区时按钮不显示(见 ChatPane 的 workspace 判定),这里只处理「点了要打开」的路径;
   * 失败一律 toast 出原因,避免「点了没反应」。
   */
  const openWorkspaceWith = async (openerId: string) => {
    const go = window.go;
    if (!go?.main?.App?.OpenWorkspaceWith) {
      opts.onNotify('当前环境不支持打开工作区');
      return;
    }
    const convId = opts.active()?.id;
    if (!convId) {
      opts.onNotify('请先创建对话');
      return;
    }
    const found = workspaceOpeners.value?.find((o) => o.id === openerId);
    const target = found ?? (openerId === 'explorer' ? explorerOpener() : null);
    try {
      const res = await go.main.App.OpenWorkspaceWith(convId, openerId);
      if (res?.error) {
        opts.onNotify(res.error);
        return;
      }
      if (!res?.path) {
        opts.onNotify('打开工作区失败:未返回工作区路径');
        return;
      }
      /* 打开成功才记住这次选择,失败不改变按钮上显示的打开方式 */
      if (target) setPickedOpener(target);
      /* 打开时 Go 端可能刚创建了默认工作区,回填给对话(状态栏路径随即可用) */
      opts.onWorkspaceOpened(convId, res.path);
    } catch {
      opts.onNotify('打开工作区失败');
    }
  };

  return { workspaceOpeners, activeOpener, loadWorkspaceOpeners, openWorkspaceWith, openWorkspaceInExplorer };
}
