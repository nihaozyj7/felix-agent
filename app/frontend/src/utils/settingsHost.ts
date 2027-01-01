import type { PromptInfo } from '../types';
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

/* ---------- 设置面板的提示词片段回调 ---------- */
export const listPrompts = async (): Promise<PromptInfo[]> => {
  const go = window.go;
  if (!go?.main?.App?.ListPrompts) {
    throw new Error('浏览器预览模式不支持编辑提示词,请运行 wails dev 后使用');
  }
  return go.main.App.ListPrompts();
};

export const savePrompt = async (key: string, text: string): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.SavePrompt) throw new Error('浏览器预览模式不支持编辑提示词');
  await go.main.App.SavePrompt(key, text);
};

export const resetPrompt = async (key: string): Promise<void> => {
  const go = window.go;
  if (!go?.main?.App?.ResetPrompt) throw new Error('浏览器预览模式不支持编辑提示词');
  await go.main.App.ResetPrompt(key);
};

export const previewPrompt = async (key: string, text: string): Promise<string> => {
  const go = window.go;
  if (!go?.main?.App?.PreviewPrompt) throw new Error('浏览器预览模式不支持编辑提示词');
  return go.main.App.PreviewPrompt(key, text);
};

/** 把全部生效片段导出成一份完整文件(整份编辑用),返回文件路径 */
export const exportPrompts = async (): Promise<string> => {
  const go = window.go;
  if (!go?.main?.App?.ExportPrompts) throw new Error('浏览器预览模式不支持导出提示词');
  return go.main.App.ExportPrompts();
};
