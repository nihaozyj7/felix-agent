import type { WailsMCPStatus } from '../wails.d';

/* ---------- 设置面板的 MCP / 技能回调 ---------- */
export const refreshMCP = async (): Promise<WailsMCPStatus[]> => {
  const go = window.go;
  if (!go?.main?.App?.RefreshMCP) {
    throw new Error('浏览器预览模式不支持 MCP');
  }
  return go.main.App.RefreshMCP();
};

export const fetchModels = async (baseURL: string, apiKey: string): Promise<string[]> => {
  const go = window.go;
  if (!go?.main?.App?.FetchModels) {
    throw new Error('浏览器预览模式不支持拉取模型,请运行 wails dev 后使用');
  }
  const res = await go.main.App.FetchModels({ baseURL, apiKey });
  if (res.error) throw new Error(res.error);
  return res.models;
};

export const listSkills = async () => {
  const go = window.go;
  if (!go?.main?.App?.ListSkills) {
    throw new Error('浏览器预览模式不支持技能');
  }
  return go.main.App.ListSkills();
};

export const defaultSkillDir = async (): Promise<string> => {
  const go = window.go;
  return go?.main?.App?.DefaultSkillDir ? go.main.App.DefaultSkillDir() : '';
};

export const browseFolder = async (): Promise<string | null> => {
  const go = window.go;
  if (!go?.main?.App?.SelectDirectory) return null;
  const dir = await go.main.App.SelectDirectory();
  return dir || null;
};

/** 在系统资源管理器中打开指定目录(技能目录路径点击) */
export const openSkillDir = (path: string): void => {
  const go = window.go;
  go?.main?.App?.OpenDirInExplorer?.(path);
};
