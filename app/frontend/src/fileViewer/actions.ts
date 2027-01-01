import { inject, type InjectionKey } from 'vue';
import type { Photo } from '../utils/chatMarkdown';
import { isImageFile, isTextFile } from '../utils/textFiles';

export type ViewerPhoto = Photo & { local?: boolean; url?: string };
export type FileItem = { path: string; name: string; isDir?: boolean; image?: boolean };
export const isPhoto = (item: FileItem) => !item.isDir && (item.image || isImageFile(item.name));
export const isHtml = (name: string) => /\.html?$/i.test(name);
export function fileActionLabel(item: FileItem) {
  if (item.isDir) return '打开文件夹';
  if (isHtml(item.name)) return '查看源码';
  return isPhoto(item) || isTextFile(item.name) ? '预览' : '查看文件';
}

export interface FileActions {
  preview: (path: string, group?: FileItem[]) => Promise<void>;
  album: (photos: Photo[], start: number) => void;
  list: (entries: FileItem[]) => void;
  external: (path: string) => Promise<void>;
  reveal: (path: string) => Promise<void>;
  html: (path: string) => Promise<void>;
}
export const fileActionsKey: InjectionKey<FileActions> = Symbol('fileActions');
export function useFileActions() {
  return inject(fileActionsKey)!;
}
