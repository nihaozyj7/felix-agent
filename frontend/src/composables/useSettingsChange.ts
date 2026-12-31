import type { Settings } from '../types';

/**
 * 设置弹层各子页(通用 / 对话 / 模型 / 工具 / MCP 与技能 / 提示词 / 系统)共用的约定。
 *
 * 设置弹层(`SettingsModal.vue`)是外壳:持有草稿、串行保存队列、标签页与自动扫描;
 * 子页只拿到当前草稿与提交函数,所有修改一律交回弹层落盘(不可原地改 draft)。
 */

/** 提交方式:now = 离散控件(下拉/开关/按钮)立即落盘;debounce = 文本/滑杆去抖落盘 */
export type SettingsChangeMode = 'now' | 'debounce';

/** 子页把整份新草稿交回设置弹层;mode=now 时可 await(等写盘完成再做后续动作) */
export type SettingsCommit = (next: Settings, mode?: SettingsChangeMode) => void | Promise<void>;

/** 全部设置子页共用的 props */
export interface SettingsSubPageProps {
  /** 设置草稿(由设置弹层持有) */
  draft: Settings;
  /** 提交新草稿 */
  onChange: SettingsCommit;
}

/**
 * 子页里的字段修改助手:
 * - `set`     — 离散控件修改,立即落盘;
 * - `setInput`— 文本逐键输入 / 滑杆拖动,去抖落盘(切页/关弹窗时由弹层统一 flush)。
 */
export function useSettingsChange(props: SettingsSubPageProps) {
  const set = <K extends keyof Settings>(k: K, v: Settings[K]): void => {
    void props.onChange({ ...props.draft, [k]: v }, 'now');
  };
  const setInput = <K extends keyof Settings>(k: K, v: Settings[K]): void => {
    void props.onChange({ ...props.draft, [k]: v }, 'debounce');
  };
  return { set, setInput };
}
