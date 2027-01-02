<script setup lang="ts">
/**
 * 设置 →「系统」子页:手机局域网访问、诊断日志(性能埋点 / 上下文埋点)。
 * 手机访问的开关走宿主回调(要起/停服务并换口令),状态展示只在打开本页时拉取一次。
 */
import { ref } from 'vue';
import QrcodeVue from 'qrcode.vue';
const qrLink = ref('');
import type { MobileWebStatus, Settings } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import { FileIcon, PhoneIcon, SpeedIcon } from './icons';
import { useSettingsChange, type SettingsCommit } from '../composables/useSettingsChange';
import { copyText } from '../utils/clipboard';
import { errText } from '../utils/format';

const props = defineProps<{
  draft: Settings;
  onChange: SettingsCommit;
  /** 轻量浮层提示(复制链接、防火墙重试结果,由设置弹层统一展示) */
  showToast: (text: string, ok?: boolean | null) => void;
  onToggleMobileWeb: (enabled: boolean) => Promise<MobileWebStatus>;
  /** 手机局域网访问:当前状态(候选链接 + 防火墙提示);服务未开启时 urls 为空 */
  onMobileWebStatus: () => Promise<MobileWebStatus>;
  /** 再次尝试放行防火墙(不换口令) */
  onRetryMobileWebFirewall: () => Promise<MobileWebStatus>;
}>();

const { set } = useSettingsChange(props);

/** 手机访问链接(首选在前)与防火墙提示 */
const mobileWebURLs = ref<string[]>([]);
const mobileWebWarning = ref('');
function applyMobileWebStatus(st: MobileWebStatus) {
  qrLink.value = '';
  mobileWebURLs.value = st.urls ?? [];
  mobileWebWarning.value = st.warning ?? '';
}
/** 打开系统页时回显已有链接(服务没关过就重启程序,口令与链接照旧) */
if (props.draft.mobileWebEnabled) {
  props.onMobileWebStatus().then(applyMobileWebStatus).catch(() => {});
}

async function toggleMobileWeb() {
  const enabled = !props.draft.mobileWebEnabled;
  try {
    const st = await props.onToggleMobileWeb(enabled);
    /* 开启时后端已生成新口令:这里一次性把开关与口令写回草稿并落盘
     * (拆成两次 set 会让「已开启 + 旧口令」短暂落盘) */
    const link = enabled ? st.urls[0] || '' : '';
    const token = link ? new URL(link).searchParams.get('token') || '' : '';
    const next = { ...props.draft, mobileWebEnabled: enabled, mobileWebToken: token,
      mobileWebPort: link ? Number(new URL(link).port || 80) : props.draft.mobileWebPort };
    await props.onChange(next, 'now');
    applyMobileWebStatus(enabled ? st : { urls: [], warning: '' });
  } catch (e) { props.showToast(errText(e), false); }
}

async function retryMobileWebFirewall() {
  try {
    applyMobileWebStatus(await props.onRetryMobileWebFirewall());
    props.showToast(mobileWebWarning.value ? '防火墙仍未放行' : '已放行防火墙', !mobileWebWarning.value);
  } catch (e) { props.showToast(errText(e), false); }
}

async function copyMobileWebURL(index = 0) {
  const link = mobileWebURLs.value[index];
  if (!link) return;
  try {
    await copyText(link);
    props.showToast('已复制手机访问链接', true);
  } catch (e) { props.showToast(`复制失败:${errText(e)}`, false); }
}

/** 打开性能日志目录(%AppData%\Felix\logs):卡顿发生后直接翻 perf-*.jsonl */
const openPerfLogDir = async () => {
  const app = window.go?.main?.App;
  if (!app?.PerfLogDir) return;
  const dir = await app.PerfLogDir().catch(() => '');
  if (dir) await app.OpenExternal(dir).catch(() => undefined);
};
const creatingPrompts = ref(false);
const createPrompts = async () => {
  const app = window.go?.main?.App;
  if (!app?.CreateCustomPrompts) return props.showToast('请在桌面版中创建提示词文件', false);
  creatingPrompts.value = true;
  try {
    const dir = await app.CreateCustomPrompts();
    const error = await app.OpenExternal(dir);
    if (error) throw new Error(error);
    props.showToast('请用文本编辑器打开 default.md', true);
  } catch (e) { props.showToast(errText(e), false); }
  finally { creatingPrompts.value = false; }
};
</script>

<template>
  <div class="settings-page">
    <SettingsGroup title="手机访问" :icon="PhoneIcon">
      <div class="setting-row">
        <div class="setting-label">手机局域网访问<small>开启后，同一局域网内的设备可访问对话。请勿分享带口令的链接。</small></div>
        <div class="setting-ctrl"><button type="button" class="btn-outline" @click="toggleMobileWeb">{{ draft.mobileWebEnabled ? '关闭服务' : '开启服务' }}</button></div>
      </div>
      <template v-if="draft.mobileWebEnabled">
        <div v-for="(link, i) in mobileWebURLs" :key="link" class="setting-row">
          <div class="setting-label">{{ i ? '备用地址' : '手机访问链接' }}<small>{{ i ? '首选地址无法打开时尝试' : '关闭后再开启会更换口令' }}</small></div>
          <div class="setting-ctrl mobile-web-actions">
            <code class="mobile-web-url">{{ link }}</code>
            <button type="button" class="btn-outline small" @click="copyMobileWebURL(i)">复制</button>
            <button type="button" class="btn-outline small" :aria-expanded="qrLink === link" @click="qrLink = qrLink === link ? '' : link">{{ qrLink === link ? '收起' : '扫码' }}</button>
          </div>
        </div>
        <div v-if="qrLink" class="flex flex-col items-center gap-2 py-3 text-text-secondary">
          <QrcodeVue :value="qrLink" :size="192" :margin="4" render-as="svg" />
          <span>手机连接同一局域网，扫码后用系统浏览器打开。请勿分享二维码。</span>
        </div>
      </template>
      <div v-if="draft.mobileWebEnabled && mobileWebWarning" class="setting-row">
        <div class="setting-label">防火墙<small class="text-error">{{ mobileWebWarning }}</small></div>
        <div class="setting-ctrl"><button type="button" class="btn-outline small" @click="retryMobileWebFirewall">重新放行</button></div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="诊断日志" :icon="SpeedIcon">
      <template #actions>
        <button class="btn-outline" @click="openPerfLogDir">打开日志目录</button>
      </template>
      <div class="setting-row">
        <div class="setting-label">性能埋点<small>记录慢操作、掉帧和进程资源，不含对话正文。卡顿时按 Ctrl+Alt+P 采集现场</small></div>
        <label class="switch" :title="draft.disablePerfLog ? '点击开启' : '点击关闭'">
          <input type="checkbox" :checked="!draft.disablePerfLog" @change="set('disablePerfLog', !($event.target as HTMLInputElement).checked)" aria-label="性能埋点" />
          <span></span>
        </label>
      </div>
      <div class="setting-row">
        <div class="setting-label">上下文埋点<small>记录每轮上下文占用、压缩和工具回填的数据，不含对话正文</small></div>
        <label class="switch" :title="draft.disableCtxLog ? '点击开启' : '点击关闭'">
          <input type="checkbox" :checked="!draft.disableCtxLog" @change="set('disableCtxLog', !($event.target as HTMLInputElement).checked)" aria-label="上下文埋点" />
          <span></span>
        </label>
      </div>
    </SettingsGroup>

    <SettingsGroup title="自定义提示词" :icon="FileIcon">
      <div class="setting-row">
        <div class="setting-label">系统提示词
          <small>仅建议熟悉模板语法的用户修改。首次创建 default.md 并打开目录，已有文件不会被覆盖。</small>
          <small>文件中的片段会覆盖内置版本。删除对应片段可恢复默认，修改后请重启 Felix。</small>
        </div>
        <div class="setting-ctrl">
          <button type="button" class="btn-outline" :disabled="creatingPrompts" @click="createPrompts">创建自定义提示词</button>
        </div>
      </div>
    </SettingsGroup>
  </div>
</template>
