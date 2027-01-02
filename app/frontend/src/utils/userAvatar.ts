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
