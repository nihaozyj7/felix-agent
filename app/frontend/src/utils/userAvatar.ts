import type { ComputedRef, InjectionKey } from 'vue';

export const userAvatarKey: InjectionKey<ComputedRef<string>> = Symbol('userAvatar');

export const avatarPresets = [
  { id: 'smile', name: '金色笑脸（默认）' },
  { id: 'cat', name: '薄荷猫咪' },
  { id: 'wink', name: '蜜桃眨眼' },
  { id: 'cool', name: '蓝莓墨镜' },
  { id: 'sleep', name: '香芋瞌睡' },
  { id: 'bear', name: '焦糖小熊' },
] as const;

// 头像不接受文件路径或外部 URL，只展示本地裁剪生成的缩略图。
export function isAvatarImage(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 64 * 1024 && value.startsWith('data:image/webp;base64,');
}
