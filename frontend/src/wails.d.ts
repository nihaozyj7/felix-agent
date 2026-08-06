/**
 * Wails v2 runtime 类型声明。
 * 在 WebView2(Wails 环境)中注入 window.runtime 与 window.go;
 * 纯浏览器模式(普通 vite dev)下两者都不存在,代码需做可选判断。
 */
import type { Settings } from './types';

export interface WailsChatMessage {
  role: 'user' | 'assistant' | 'system';
  content: string;
}

export interface WailsStreamRequest {
  prompt: string;
  history: WailsChatMessage[];
  model: string;
  convId: string;
  requestId: string;
  thinking: boolean;
}

export interface WailsUsage {
  promptTokens: number;
  completionTokens: number;
  cacheHitTokens: number;
  cacheMissTokens: number;
}

/** Go 端 runtime.EventsEmit("chat:stream", ...) 的事件载荷 */
export interface WailsStreamEvent {
  kind: 'start' | 'chunk' | 'done' | 'error';
  convId: string;
  requestId: string;
  model?: string;
  delta?: string;
  thinkDelta?: string;
  content?: string;
  thinkContent?: string;
  error?: string;
  usage?: WailsUsage;
  firstMs?: number;
  totalMs?: number;
}

export interface WailsMetaResult {
  title: string;
  summary: string;
  error: string;
}

export interface WailsModelListRequest {
  baseURL: string;
  apiKey: string;
}

export interface WailsModelListResult {
  models: string[];
  error: string;
}

declare global {
  interface Window {
    runtime?: {
      WindowMinimise: () => void;
      WindowToggleMaximise: () => void;
      WindowIsMaximised: () => Promise<boolean>;
      Quit: () => void;
      BrowserOpenURL: (url: string) => void;
      EventsOn: (topic: 'chat:stream', callback: (data: WailsStreamEvent) => void) => () => void;
      EventsOff: (topic: string, ...more: string[]) => void;
    };
    go?: {
      main: {
        App: {
          StartStream: (req: WailsStreamRequest) => void;
          StopStream: (requestId: string) => void;
          GenerateMeta: (text: string) => Promise<WailsMetaResult>;
          GetConfig: () => Promise<Settings>;
          SaveConfig: (cfg: Settings) => Promise<void>;
          FetchModels: (req: WailsModelListRequest) => Promise<WailsModelListResult>;
        };
      };
    };
  }
}

export {};
