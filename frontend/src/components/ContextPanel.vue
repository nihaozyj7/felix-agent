/**
 * 常驻上下文弹层(顶栏「上下文」按钮):编辑 AGENTS.md / MEMORY.md / 全局记忆。
 *
 * 三份文件都是每轮无条件注入 system prompt 常驻前缀的资产——AGENTS.md 是项目规范
 * (常驻指令),另外两份是记忆。平时由模型侧的 memory 工具与写工具维护;本层给用户
 * 一个直接改同一份文件的门:保存后下一轮对话即生效(宿主每轮重新读盘组装
 * system prompt),不必重启对话或重新加载工作区。
 * 三个 tab 各自保留未保存的草稿,来回切换不丢。
 * 经 Portal 挂到 body:消息列表的 content-visibility 会改变 fixed 的参照系。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import Portal from './Portal.vue';
import { CloseIcon } from './icons';
import type { WailsMemoryFile, WailsMemorySnapshot } from '../wails.d';

const props = defineProps<{
  convId: string;
  onClose: () => void;
  /** 手动压缩上下文:交给压缩子 agent,返回摘要与覆盖条数 */
  onCompress?: (quality: 'quality' | 'max') => Promise<{ summary: string; coveredCount: number }>;
}>();

type Scope = 'agents' | 'project' | 'global';
type TabKey = Scope | 'compact';

const fileTabs: { scope: Scope; label: string; hint: string }[] = [
  { scope: 'agents', label: '项目规范', hint: 'AGENTS.md:本工作区的开发约定与命令,每轮注入' },
  { scope: 'project', label: '工作区记忆', hint: 'MEMORY.md:本工作区的事实与教训,由 memory 工具维护' },
  { scope: 'global', label: '全局记忆', hint: 'global_memory.md:所有对话共享' },
];

/* 「压缩」不是一份文件,而是手动触发一次上下文压缩——它不需要草稿与保存,
 * 所以单独成 tab、单独渲染(见模板里的 v-if),不进 drafts。 */
const tabs: { scope: TabKey; label: string; hint: string }[] = [
  ...fileTabs,
  { scope: 'compact', label: '压缩', hint: '把已经不用的旧回合交给压缩子 agent 整理成纪要' },
];

const snap = ref<WailsMemorySnapshot | null>(null);
const drafts = reactive<Record<Scope, string>>({ agents: '', project: '', global: '' });
const active = ref<TabKey>('agents');
const saving = ref(false);
const loadError = ref('');
const error = ref('');
const hint = ref('');

/** 当前 tab 对应的草稿键(「压缩」tab 不是文件,返回 null) */
const scopeKey = computed<Scope | null>(() =>
  active.value === 'compact' ? null : (active.value as Scope),
);

/** 编辑器里的「当前 tab」换成更短的局部变量,模板里少写几层。
 *  「压缩」tab 没有草稿(不是一份文件),读写都退化成空串/无操作。 */
const draft = computed({
  get: () => {
    const k = scopeKey.value;
    return k ? drafts[k] : '';
  },
  set: (v: string) => {
    const k = scopeKey.value;
    if (k) drafts[k] = v;
  },
});

/** 当前 tab 对应的文件快照(路径/预算/已保存内容) */
const current = computed<WailsMemoryFile | null>(() =>
  snap.value && active.value !== 'compact' ? snap.value[active.value] : null,
);

/** 该 tab 是否有未保存改动(「压缩」tab 没有草稿) */
const tabDirty = (key: TabKey): boolean => {
  if (key === 'compact' || !snap.value) return false;
  return drafts[key] !== snap.value[key].content;
};

/** 当前草稿字节数:与后端同一口径(UTF-8 字节),预算按字节算 */
const used = computed(() => {
  const k = scopeKey.value;
  return k ? new TextEncoder().encode(drafts[k]).length : 0;
});
const budget = computed(() => current.value?.budget ?? 0);
const overBudget = computed(() => budget.value > 0 && used.value > budget.value);
const dirty = computed(() => {
  const k = scopeKey.value;
  const cur = current.value;
  return !!k && !!cur && drafts[k] !== cur.content;
});

const api = () => window.go?.main?.App;

/* 当前 tab 是否可编辑:没有对话 id(应用刚启动/未选对话)时后端给不出工作区文件路径 */
const editable = computed(() => !!current.value?.path);

/** 预算展示:AGENTS.md 不限(预算 0),记忆按字节上限 */
const budgetText = computed(() =>
  budget.value > 0
    ? `已用 ${used.value} / ${budget.value} 字节${overBudget.value ? '(超出上限,请精简后再保存)' : ''}`
    : `已用 ${used.value} 字节(本项目规范不设上限,但它每轮都注入,别写太长)`,
);

const load = async () => {
  // 三种失败原因分别给话,不再统一报「浏览器预览模式」——
  // 那句提示曾把「前端没有宿主」「exe 缺接口」「没有对话」混成一句,查不出到底哪一步不对。
  if (!window.go) {
    loadError.value = '浏览器预览模式(npm run dev)没有宿主,读不到这些文件';
    return;
  }
  const a = api();
  if (!a?.GetMemories) {
    loadError.value = '桌面端没有上下文接口(前端与 exe 版本不一致),请完全退出应用后重新打开';
    return;
  }
  loadError.value = '';
  try {
    const s = await a.GetMemories(props.convId || '');
    snap.value = s;
    drafts.agents = s.agents.content;
    drafts.project = s.project.content;
    drafts.global = s.global.content;
  } catch (e) {
    loadError.value = String((e as Error)?.message || e);
  }
};

/* 关层保护:草稿有改动时按两次才关(第一次只提示),遮罩点击与 Esc 同一口径,避免手滑丢改动 */
let closeArmed = false;

/* 手动压缩(「压缩」tab):后端会起一个压缩子 agent 逐段读原文,同步跑几分钟很正常。
 * 本层只负责按钮状态与结果提示,历史组装与 compacted 回写在 App 侧的 onCompress 里。 */
const compressBusy = ref(false);
const compressError = ref('');
const compressDone = ref('');

const runCompress = async (quality: 'quality' | 'max') => {
  if (compressBusy.value || !props.onCompress) return;
  compressBusy.value = true;
  compressError.value = '';
  compressDone.value = '';
  try {
    const r = await props.onCompress(quality);
    compressDone.value = `已压缩:整理 ${r.coveredCount} 条历史,摘要 ${r.summary.length} 字(下一次发送起生效)`;
  } catch (e) {
    compressError.value = String((e as Error)?.message || e);
  } finally {
    compressBusy.value = false;
  }
};

const switchTab = (scope: TabKey) => {
  active.value = scope;
  error.value = '';
  hint.value = '';
  compressError.value = '';
  closeArmed = false;
};

/** 丢弃草稿,回到该份记忆已保存的内容 */
const restore = () => {
  const k = scopeKey.value;
  if (!k || !current.value) return;
  drafts[k] = current.value.content;
  error.value = '';
  hint.value = '';
  closeArmed = false;
};

const save = async () => {
  const a = api();
  const k = scopeKey.value;
  if (!k) return;
  if (!a?.SaveMemory || saving.value || !dirty.value || overBudget.value || !editable.value) return;
  saving.value = true;
  error.value = '';
  hint.value = '';
  try {
    const file = await a.SaveMemory(props.convId || '', k, drafts[k]);
    if (snap.value) snap.value[k] = file;
    drafts[k] = file.content;
    hint.value =
      k === 'agents'
        ? '已保存,下一轮对话即生效(AGENTS.md 不在影子仓库里自动提交,需要时自行 git commit)'
        : '已保存,下一轮对话即生效';
    closeArmed = false;
  } catch (e) {
    error.value = String((e as Error)?.message || e);
  } finally {
    saving.value = false;
  }
};

/* 关层保护:草稿有改动时按两次才关(第一次只提示),遮罩点击与 Esc 同一口径,避免手滑丢改动 */
const tryClose = () => {
  if (dirty.value && !closeArmed) {
    closeArmed = true;
    hint.value = '有未保存的改动:再点一次关闭(或按一次 Esc)放弃改动,或先点保存/还原';
    return;
  }
  props.onClose();
};

const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') tryClose();
};
onMounted(() => {
  void load();
  window.addEventListener('keydown', onKey);
});
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <Portal>
    <div class="overlay" v-dismiss="tryClose">
      <!-- 骨架与设置弹层同一套(settings-dialog / settings-head / settings-tabs / set-tab):
           两者都是「顶栏/底栏色块 + pane 底 + 内容卡片」的浮层语言,尺寸也一致,
           不要再退回 .dialog-head 那套描边骨架 -->
      <div class="dialog settings-dialog mem-dialog" role="dialog" aria-label="上下文" @click.stop>
        <div class="settings-head">
          <span class="settings-title"><span class="mono">CONTEXT</span>上下文</span>
          <!-- 分类标签就在标题栏内,紧贴标题左对齐 -->
          <div class="settings-tabs" role="tablist" aria-label="文件范围">
            <button
              v-for="t in tabs"
              :key="t.scope"
              class="set-tab"
              :class="{ active: t.scope === active }"
              role="tab"
              :aria-selected="t.scope === active"
              :title="t.hint"
              @click="switchTab(t.scope)"
            >
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                <template v-if="t.scope === 'agents'"><path d="M8 3h8l4 4v14H4V3h4Z" /><path d="M8 10h8M8 14h6" /></template>
                <template v-else-if="t.scope === 'project'"><path d="M6 3h12v18l-6-4-6 4V3Z" /></template>
                <template v-else-if="t.scope === 'global'"><circle cx="12" cy="12" r="9" /><path d="M3 12h18M12 3c2.6 2.7 2.6 15.3 0 18" /></template>
                <template v-else><path d="M4 6h16M4 12h10M4 18h6" /><path d="m16 15 4 3-4 3" /></template>
              </svg>
              <span class="set-tab-label" :data-label="t.label">{{ t.label }}</span>
              <span
                v-if="tabDirty(t.scope)"
                class="mem-dot"
                title="有未保存的改动"
              ></span>
            </button>
          </div>
          <button class="icon-btn" title="关闭" aria-label="关闭上下文面板" @click="tryClose">
            <CloseIcon />
          </button>
        </div>
        <div v-if="loadError" class="mem-empty">{{ loadError }}</div>
        <!-- 「压缩」tab:不是一份文件,而是手动触发一次上下文压缩(两档压缩率) -->
        <div v-else-if="active === 'compact'" class="settings-body">
          <div class="mem-compact">
            <p class="mem-compact-desc">
              把当前对话里已经不用的旧回合,交给压缩子 agent 整理成纪要:它会逐段读完原文、写笔记,
              再把结论汇总成摘要替换掉这些旧内容。已被压缩过的部分不会重复处理。
            </p>
            <p class="mem-compact-desc">
              最近两个回合与当前回合的尾部会原样保留 —— 正在用的文件与刚跑的命令不该被压掉。
              子 agent 会逐段读原文,可能跑几分钟;期间对话里不会有输出。
            </p>
            <div class="mem-compact-row">
              <button
                class="btn-solid"
                :disabled="compressBusy || !onCompress"
                title="结论、待办、约束与关键路径都留住(宁可长一些,也不丢信息)"
                @click="runCompress('quality')"
              >
                保留质量
              </button>
              <button
                class="btn-outline"
                :disabled="compressBusy || !onCompress"
                title="只保留之后仍然有用的结论与待办,过程与试错细节全部丢弃"
                @click="runCompress('max')"
              >
                极致压缩
              </button>
            </div>
            <div v-if="compressBusy" class="mem-note is-hint">
              压缩进行中:子 agent 正在逐段读取并整理,可能需要几分钟…
            </div>
            <div v-else-if="compressError" class="mem-note is-error">{{ compressError }}</div>
            <div v-else-if="compressDone" class="mem-note is-hint">{{ compressDone }}</div>
          </div>
        </div>
        <div v-else class="settings-body">
          <div class="mem-path" :title="current?.path || ''">{{ current?.path || '—' }}</div>
          <div class="mem-edit">
            <textarea
              v-model="draft"
              class="mem-area"
              spellcheck="false"
              :disabled="!editable"
              :placeholder="
                editable
                  ? active === 'agents'
                    ? '暂无项目规范:写本工作区的目录约定、构建与验证命令等,每轮都会读到'
                    : '暂无记忆内容:每行一条,模型每一轮对话都会读到它'
                  : '当前没有打开的对话,本项目规范与工作区记忆不可读写;切到「全局记忆」仍可编辑'
              "
              aria-label="文件内容"
            ></textarea>
          </div>
          <div v-if="error" class="mem-note is-error">{{ error }}</div>
          <div v-else-if="hint" class="mem-note is-hint">{{ hint }}</div>
          <div v-else-if="!editable" class="mem-note">当前没有打开的对话,本项目规范与工作区记忆暂不可编辑。</div>
          <div class="mem-foot">
            <span class="mem-budget" :class="overBudget ? 'is-over' : ''">{{ budgetText }}</span>
            <div class="flex-1"></div>
            <button
              class="btn-outline"
              :disabled="!editable || !dirty || saving"
              title="丢弃改动,回到已保存的内容"
              @click="restore"
            >
              还原
            </button>
            <button
              class="btn-solid"
              :disabled="!editable || !dirty || saving || overBudget"
              title="保存后下一轮对话即生效"
              @click="save"
            >
              {{ saving ? '保存中…' : '保存' }}
            </button>
          </div>
        </div>
      </div>
    </div>
  </Portal>
</template>

<style scoped>
/* 本层只写设置弹层没覆盖的部分(路径行 / 编辑卡片 / 提示行 / 底栏),
 * 标题栏、tab、按钮一律复用全局的 settings-* / set-tab / btn-* 类,两边才不会各长各的。 */

/* tab 上的「有未保存改动」圆点(设置里同类小标记叫 .nav-count) */
.mem-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  margin-left: 2px;
  border-radius: 50%;
  flex: none;
  background: var(--status);
}

/* 路径行:单行省略,弹层变宽后仍不换行挤占编辑区;
 * 左右内边距 20px = settings-content 的 px-5,与设置正文左边缘对齐 */
.mem-path {
  flex: none;
  padding: 16px 20px 8px;
  font-size: 11px;
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 编辑区:等宽字体便于按行看条目;高度跟随弹层,不再需要手动 resize 拖拽 */
.mem-edit {
  flex: 1;
  min-height: 0;
  display: flex;
  padding: 0 20px 8px;
}
/* 编辑器 = 弹层底(--pane)上的一张 --bg 卡片,与设置里 .section 卡片同一层次语言:
 * 不用描边,靠底色差区分;聚焦时才补一圈主色柔光(设置的输入控件同款) */
.mem-area {
  flex: 1;
  width: 100%;
  resize: none;
  padding: 14px 16px;
  border: 0;
  border-radius: var(--card-radius);
  background: var(--bg);
  color: var(--text);
  font-family: ui-monospace, 'Cascadia Code', Consolas, 'Courier New', monospace;
  font-size: 12.5px;
  line-height: 1.7;
  outline: none;
  transition: box-shadow 0.15s;
}
.mem-area:focus {
  box-shadow: var(--focus-ring);
}
.mem-area:disabled {
  opacity: 0.6;
  cursor: default;
}

.mem-note {
  flex: none;
  padding: 0 20px 8px;
  font-size: 11px;
  color: var(--text-secondary);
}
.mem-note.is-error {
  color: var(--error);
}
.mem-note.is-hint {
  color: var(--success);
}

/* 操作行:与设置的内容区同一语言 —— 直接浮在弹层底(--pane)上,不描边、不铺色块:
 * 底栏若铺 --sidebar,深色主题下它与编辑卡片同为 --bg,中间那道缝隙会把底栏切成
 * 「又一张卡片」,反而多出一层。上下留白与 settings-content 的 px-5 / pb-6 对齐 */
.mem-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 20px 16px;
}
.mem-budget {
  font-size: 11px;
  color: var(--text-secondary);
}
.mem-budget.is-over {
  color: var(--error);
}

.mem-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 13px;
  color: var(--text-secondary);
}

/* 「压缩」tab:一段说明 + 两档按钮(保留质量 / 极致压缩)。
 * 底色与内边距沿用设置里的内容区口径(px-5),与其它 tab 左边缘对齐 */
.mem-compact {
  padding: 8px 20px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.mem-compact-desc {
  font-size: 12.5px;
  line-height: 1.7;
  color: var(--text-secondary);
}
.mem-compact-row {
  display: flex;
  gap: 8px;
  padding-top: 4px;
}
</style>
