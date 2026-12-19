import { ref } from 'vue';
import type { MCPStatus, Skill } from '../types';

/**
 * 设置页的「自动扫描」(从 SettingsModal.vue 抽出):
 *
 * 设置页打开期间定时比对 MCP 连接状态与技能列表,数据无变化时不触发任何重渲染;
 * 进入设置时先做一次 full 扫描(按当前设置重连/校验 MCP)。
 */

/** 定时静默比对的间隔(ms) */
const AUTO_SCAN_MS = 5000;

/** 粗粒度深比较:结果相同就不更新,避免无谓的界面抖动 */
const sameJSON = (a: unknown, b: unknown): boolean => JSON.stringify(a) === JSON.stringify(b);

/** Go 侧可能返回 nil / 非数组(异常时),统一归一成数组,避免下游 .find/.some 抛错 */
const asStatusList = (v: unknown): MCPStatus[] => (Array.isArray(v) ? (v as MCPStatus[]) : []);

export interface UseSettingsScanOptions {
  /** MCP:刷新连接并返回状态(会按当前设置重连) */
  onRefreshMCP: () => Promise<MCPStatus[]>;
  /** 技能:扫描列表 */
  onListSkills: () => Promise<Skill[]>;
  /** 技能:默认目录(始终扫描) */
  onDefaultSkillDir: () => Promise<string>;
  /** 技能页当前是否正在看:定时比对只在它为真时才重扫技能目录。
   *  ListSkills 是「枚举技能目录全树 + 逐技能读 SKILL.md」的同步磁盘 IO,
   *  设置常开时每 5s 扫一次纯属白花;切到技能页时会主动补一次刷新,列表不会过期。 */
  skillsActive?: () => boolean;
}

export function useSettingsScan(opts: UseSettingsScanOptions) {
  /** MCP 连接状态(null = 尚未扫描) */
  const mcpStatus = ref<MCPStatus[] | null>(null);
  const mcpError = ref<string | null>(null);
  /** 技能列表 */
  const skills = ref<Skill[]>([]);
  /** 默认技能目录(始终扫描) */
  const defaultSkillDir = ref('');
  const skillError = ref<string | null>(null);

  let autoScanTimer: number | null = null;

  /** 静默扫描技能(默认目录 + 用户目录) */
  const scanSkillsQuiet = async () => {
    try {
      const [list, dir] = await Promise.all([opts.onListSkills(), opts.onDefaultSkillDir()]);
      if (!sameJSON(list, skills.value)) skills.value = Array.isArray(list) ? list : [];
      if (dir !== defaultSkillDir.value) defaultSkillDir.value = dir;
      skillError.value = null;
    } catch (e) {
      skillError.value = e instanceof Error ? e.message : String(e);
    }
  };

  /** 静默读取 MCP 连接状态(只读,不触发重连) */
  const scanMCPQuiet = async () => {
    try {
      const api = window.go?.main?.App;
      if (!api?.MCPStatusList) return;
      const st = await api.MCPStatusList();
      if (!sameJSON(st, mcpStatus.value)) mcpStatus.value = asStatusList(st);
    } catch {
      /* 轮询失败静默忽略:界面保留上一次结果 */
    }
  };

  /** 一次扫描:full=true 时先按当前设置重连/校验 MCP(进入设置时用) */
  const autoScan = async (full: boolean) => {
    if (full) {
      try {
        const st = await opts.onRefreshMCP();
        if (!sameJSON(st, mcpStatus.value)) mcpStatus.value = asStatusList(st);
        mcpError.value = null;
      } catch (e) {
        mcpError.value = e instanceof Error ? e.message : String(e);
      }
    } else {
      await scanMCPQuiet();
    }
    /* 非首次扫描只在技能页可见时重扫(全树读盘不进 5s 定时器);首次扫描照旧全做,
     * 保证第一次点开技能页时列表已就绪 */
    if (full || !opts.skillsActive || opts.skillsActive()) await scanSkillsQuiet();
  };

  /** 设置页打开期间自动扫描(进入即扫 + 定时比对) */
  const startAutoScan = () => {
    stopAutoScan();
    void autoScan(true);
    autoScanTimer = window.setInterval(() => void autoScan(false), AUTO_SCAN_MS);
  };

  const stopAutoScan = () => {
    if (autoScanTimer !== null) {
      window.clearInterval(autoScanTimer);
      autoScanTimer = null;
    }
  };

  return { mcpStatus, mcpError, skills, defaultSkillDir, skillError, scanSkillsQuiet, scanMCPQuiet, autoScan, startAutoScan, stopAutoScan };
}
