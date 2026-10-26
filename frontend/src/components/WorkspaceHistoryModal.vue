<script setup lang="ts">
import { ref, watch } from 'vue';
import { CloseIcon, HistoryIcon } from './icons';

interface WorkspaceCommit {
  hash: string;
  short: string;
  message: string;
  when: string;
  files: number;
}

export interface RevertSnapshot {
  convId: string;
  title: string;
  summary: string;
  time: string;
  messages: unknown;
}

const props = defineProps<{
  open: boolean;
  convId: string;
  onClose: () => void;
  /** 回退成功并携带对话快照时回调(前端据此恢复对话消息) */
  onReverted: (snapshot: RevertSnapshot) => void;
}>();

const commits = ref<WorkspaceCommit[] | null>(null);
const error = ref<string | null>(null);
const busy = ref(false);
const confirmHash = ref<string | null>(null);

/** 工作区版本历史:对话完成自动提交,可回退到任一版本(代码 + 对话) */
const load = async () => {
  if (!window.go?.main?.App?.ListWorkspaceCommits) {
    error.value = '浏览器预览模式不支持版本历史';
    return;
  }
  error.value = null;
  busy.value = true;
  try {
    const list = await window.go.main.App.ListWorkspaceCommits(props.convId);
    commits.value = list;
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
    commits.value = [];
  } finally {
    busy.value = false;
  }
};

/* 打开或切换对话时加载提交列表(合并监听避免同 tick 并发请求)。
 * 组件由外层 v-if 控制、仅在打开时创建,immediate 确保创建即加载。 */
watch(
  () => [props.open, props.convId] as const,
  ([open]) => {
    if (!open) return;
    commits.value = null;
    confirmHash.value = null;
    void load();
  },
  { immediate: true }
);

/* Esc 关闭(组件仅在打开时创建,immediate 确保监听注册) */
watch(
  () => props.open,
  (open) => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') props.onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  },
  { immediate: true }
);

const doRevert = async (hash: string) => {
  if (!window.go?.main?.App?.RevertWorkspace) return;
  busy.value = true;
  try {
    const res = await window.go.main.App.RevertWorkspace(props.convId, hash);
    if (!res.ok) {
      error.value = res.error || '回退失败';
      confirmHash.value = null;
      return;
    }
    confirmHash.value = null;
    props.onClose();
    if (res.snapshot) props.onReverted(res.snapshot);
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
    confirmHash.value = null;
  } finally {
    busy.value = false;
  }
};
</script>

<template>
  <div v-if="open" class="overlay" @click="onClose">
    <div class="dialog w-[560px] max-w-[92vw]" @click.stop>
      <div class="dialog-head">
        <span class="flex items-center gap-1.5 text-[13px] text-text">
          <HistoryIcon /> 工作区版本历史
        </span>
        <button class="icon-btn" aria-label="关闭" @click="onClose">
          <CloseIcon />
        </button>
      </div>
      <div class="dialog-body">
        <div class="flex gap-2 mt-2" style="margin-bottom: 8px">
          <span class="set-hint">每次对话完成会自动提交一次(代码 + 对话快照)</span>
        </div>
        <div v-if="error" class="set-hint" style="color: var(--error); margin-bottom: 8px">{{ error }}</div>
        <!-- 加载中:打开即拉取,给一个转圈 + 文案(不再提供手动刷新按钮) -->
        <div v-if="commits === null" class="flex flex-col items-center justify-center gap-2 py-8">
          <span class="proc-spin" style="width: 16px; height: 16px"></span>
          <span class="text-[12px] text-text-secondary">正在加载版本记录…</span>
        </div>
        <div v-else-if="commits.length === 0" class="candidate-empty">暂无提交记录(对话完成后会自动创建)</div>
        <div v-else class="flex flex-col gap-1.5 max-h-[46vh] overflow-auto scroll">
          <div v-for="c in commits" :key="c.hash" class="border border-border rounded-md px-2.5 py-2 flex flex-col gap-1.5">
            <div class="flex items-center gap-2 min-w-0">
              <span class="font-mono text-[11px] text-accent flex-none">{{ c.short }}</span>
              <span class="text-[12.5px] text-text overflow-hidden text-ellipsis whitespace-nowrap flex-1 min-w-0">{{ c.message }}</span>
              <span class="text-[11px] text-text-secondary flex-none">{{ c.when }} · {{ c.files }} 个文件</span>
            </div>
            <template v-if="confirmHash === c.hash">
              <div class="flex items-center gap-2 pt-1.5" style="border-top: 1px dashed var(--border)">
                <span class="set-hint">回退将丢失此版本之后的文件改动与对话,确认?</span>
                <button class="btn-outline small ml-auto" @click="confirmHash = null">取消</button>
                <button class="btn-danger small" :disabled="busy" @click="() => void doRevert(c.hash)">
                  确认回退
                </button>
              </div>
            </template>
            <button v-else class="btn-outline small self-end" @click="confirmHash = c.hash">
              回退到此
            </button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
