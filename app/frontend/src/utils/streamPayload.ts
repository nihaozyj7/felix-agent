import type { ChatMessage, PickedFile, PickedImage, ThinkingLevel } from '../types';
import type { WailsChatMessage } from '../wails.d';

/* 一轮请求的纯数据构造(从 App.vue 的 sendPrompt 中抽出)。
 *
 * 这里只做「把入参变成对象」,不碰任何响应式状态、不发请求:
 *   - 用户消息气泡(附件只留路径与文件名,base64 不进对话数据)
 *   - 首条消息的占位标题/摘要
 *   - AI 占位气泡(流式回填的容器)
 *   - StartStream 的请求载荷(窗口/输出上限/压缩摘要等一次性算好)
 *
 * 抽出的动机是可测试性与可读性:sendPrompt 剩下的是事件分派(段模型、提示音、
 * 工具确认),那部分与 25 项宿主状态交织,留在组件里反而比注入依赖更好读。
 */

/** 附件落进气泡时的形状:只留路径与文件名,缩略图渲染时再按 path 取 */
function filesOf(files?: PickedFile[]) {
  return (files || []).map((f) => ({ path: f.path, name: f.name, isDir: !!f.isDir }));
}

export interface BuildUserMessageArgs {
  id: string;
  time: string;
  prompt: string;
  images?: PickedImage[];
  files?: PickedFile[];
}

/** 用户消息与引导只留附件引用，避免 base64 进对话数据 */
export function messageAttachments(a: Pick<BuildUserMessageArgs, 'images' | 'files'>) {
  const imgs = (a.images || []).filter((p) => !p.error).map((p) => ({ path: p.path, name: p.name }));
  const fls = filesOf(a.files);
  return {
    ...(imgs.length ? { images: imgs } : {}),
    ...(fls.length ? { files: fls } : {}),
  };
}

export function buildUserMessage(a: BuildUserMessageArgs): ChatMessage {
  return {
    id: a.id,
    role: 'user',
    time: a.time,
    text: a.prompt,
    ...messageAttachments(a),
  };
}

/** AI 占位气泡(流式回填的容器;startedAt 用于气泡右下角实时耗时) */
export function buildAiPlaceholder(id: string, time: string, startedAt: number): ChatMessage {
  return { id, role: 'ai', time, text: '', think: '', streaming: true, startedAt };
}

export interface BuildStreamPayloadArgs {
  permissionMode?: 'ask' | 'auto' | 'yolo';
  loopMode?: boolean;
  loopTask?: string;
  loopCheckpoint?: string;
  loopOriginal?: string;
  loopGuides?: string[];
  prompt: string;
  history: WailsChatMessage[];
  model: string;
  convId: string;
  requestId: string;
  thinking: ThinkingLevel;
  maxContextTokens: number;
  maxOutputTokens: number;
  compactedSummary: string;
  compactedCount: number;
  images?: PickedImage[];
  files?: PickedFile[];
}

/** StartStream 的请求载荷:附件与压缩摘要一次性摊平,调用点不再拼对象 */
export function buildStreamPayload(a: BuildStreamPayloadArgs) {
  return {
    permissionMode: a.permissionMode,
    loopMode: a.loopMode,
    loopTask: a.loopTask,
    loopCheckpoint: a.loopCheckpoint,
    loopOriginal: a.loopOriginal,
    loopGuides: a.loopGuides,
    prompt: a.prompt,
    history: a.history,
    model: a.model,
    convId: a.convId,
    requestId: a.requestId,
    thinking: a.thinking,
    maxContextTokens: a.maxContextTokens,
    maxOutputTokens: a.maxOutputTokens,
    compactedSummary: a.compactedSummary,
    compactedCount: a.compactedCount,
    images: (a.images || []).map((p) => ({ path: p.path, name: p.name })),
    files: filesOf(a.files),
  };
}
