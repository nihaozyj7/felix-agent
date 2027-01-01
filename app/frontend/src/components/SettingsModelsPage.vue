<script setup lang="ts">
/**
 * 设置 →「模型」子页:服务连接、模型列表(增删改)、各角色模型与上下文压缩/Loop 验收。
 * 业务逻辑在 `composables/useModelSettings`;本组件只负责模板与把修改交回设置弹层落盘。
 */
import { ref } from 'vue';
import type { Settings } from '../types';
import ModelPicker from './ModelPicker.vue';
import SettingsGroup from './SettingsGroup.vue';
import FelixHint from './FelixHint.vue';
import {
  BotIcon, CheckIcon, CompressIcon, EditIcon, EyeIcon, EyeOffIcon, ForkIcon, ListBoxIcon, XSmallIcon,
} from './icons';
import { useModelSettings, type CommitMode } from '../composables/useModelSettings';

const props = defineProps<{
  /** 设置草稿(由设置弹层持有;本页不做原地修改,一律走 onChange 交回新对象) */
  draft: Settings;
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>;
  /** 提交新草稿:mode=now 立即落盘,mode=debounce 走文本/滑杆的去抖落盘 */
  onChange: (next: Settings, mode?: CommitMode) => void;
  /** 轻量浮层提示(测试连接结果等,由设置弹层统一展示) */
  showToast: (text: string, ok?: boolean | null) => void;
}>();

const {
  modelEditOpen,
  modelEditDraft,
  modelEditErr,
  openEditModel,
  closeEditModel,
  saveModelEdit,
  modelCtxLabel,
  outputLabel,
  modelCtxHint,
  removeModel,
  selectModel,
  loadModelCaps,
  fetching,
  candidates,
  fetchError,
  testing,
  addingModel,
  modelNameInput,
  modelComboOpen,
  modelNameRef,
  openAddModel,
  cancelAddModel,
  openModelCombo,
  pickModelName,
  canAddModel,
  modelSuggestions,
  confirmAddModel,
  fetchModels,
} = useModelSettings({
  draft: () => props.draft,
  commit: (next, mode) => props.onChange(next, mode),
  onFetchModels: (baseURL, apiKey) => props.onFetchModels(baseURL, apiKey),
  showToast: (text, ok) => props.showToast(text, ok),
});

/** API 密钥是否明文显示(仅本页使用;每次打开设置重新挂载,默认隐藏) */
const showKey = ref(false);

/** 输入类字段(文本逐键输入、滑杆拖动):去抖落盘,切页/关弹窗时由弹层统一 flush */
const setInput = <K extends keyof Settings>(k: K, v: Settings[K]) => {
  props.onChange({ ...props.draft, [k]: v }, 'debounce');
};
</script>

<template>
  <div class="settings-page">
    <SettingsGroup title="服务连接" :icon="ForkIcon">
      <div class="setting-row">
        <div class="setting-label">
          API 地址<small>兼容 OpenAI 格式的服务端点</small>
        </div>
        <div class="setting-ctrl wide">
          <input
            class="qs-input"
            aria-label="API 地址"
            placeholder="https://api.deepseek.com/v1"
            :value="draft.apiServer"
            @input="setInput('apiServer', ($event.target as HTMLInputElement).value)"
            spellcheck="false"
          />
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          API 密钥<small>仅保存在本机，不随对话上传</small>
        </div>
        <div class="setting-ctrl wide">
          <span class="pass-field" style="flex: 1; position: relative; display: flex; align-items: center; min-width: 0">
            <input
              class="qs-input"
              style="flex: 1; min-width: 0; padding-right: 30px"
              :type="showKey ? 'text' : 'password'"
              aria-label="API 密钥"
              placeholder="sk-…"
              :value="draft.apiKey"
              @input="setInput('apiKey', ($event.target as HTMLInputElement).value)"
              spellcheck="false"
            />
            <button
              class="icon-btn"
              style="position: absolute; right: 2px; width: 26px; height: 26px"
              :title="showKey ? '隐藏密钥' : '显示密钥'"
              :aria-label="showKey ? '隐藏密钥' : '显示密钥'"
              @click="showKey = !showKey"
            >
              <EyeOffIcon v-if="showKey" />
              <EyeIcon v-else />
            </button>
          </span>
          <button
            class="btn-outline"
            :disabled="testing || !draft.apiServer.trim() || !draft.apiKey.trim()"
            @click="() => void fetchModels(true)"
          >
            {{ testing ? '测试中…' : '测试连接' }}
          </button>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="模型列表" :icon="ListBoxIcon">
      <template #actions>
        <button
          v-if="!addingModel"
          class="btn-outline"
          title="添加模型(可从 API 的 /models 列表中选择,也可自行输入)"
          @click="openAddModel"
        >
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.09" stroke-linecap="round" width="14" height="14"><path d="M12 5v14M5 12h14" /></svg>
          添加模型
        </button>
      </template>
      <!-- 添加模型:模型名是可输入下拉(点击时从 API 拉取 /models 候选) -->
      <div v-if="addingModel" class="model-add-row">
        <div class="mm-combo">
          <input
            ref="modelNameRef"
            class="qs-input mm-combo-input"
            placeholder="输入模型 ID,或点击展开 API 模型列表"
            v-model="modelNameInput"
            spellcheck="false"
            @focus="openModelCombo"
            @click="openModelCombo"
            @input="modelComboOpen = true"
            @keydown.enter.prevent="confirmAddModel"
            @keydown.esc.prevent="modelComboOpen = false"
          />
          <button
            class="mm-combo-btn"
            :class="{ open: modelComboOpen }"
            :aria-expanded="modelComboOpen"
            aria-label="展开可用模型列表"
            @click="modelComboOpen ? (modelComboOpen = false) : openModelCombo()"
          >
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
              <path d="m6 9 6 6 6-6" />
            </svg>
          </button>
          <div v-if="modelComboOpen" class="mm-combo-mask" v-dismiss="() => (modelComboOpen = false)"></div>
          <div v-if="modelComboOpen" class="mm-combo-menu" role="listbox">
            <div v-if="fetching" class="mm-combo-tip">正在从 {{ draft.apiServer.trim() || 'API 地址' }}/models 拉取模型…</div>
            <div v-else-if="fetchError" class="mm-combo-tip err">
              <span>{{ fetchError }}</span>
              <button class="mm-combo-retry" @click="() => void fetchModels(false)">重试</button>
            </div>
            <div v-else-if="modelSuggestions.length === 0" class="mm-combo-tip">
              {{ (candidates?.length ?? 0) === 0 ? 'API 未返回模型,可直接输入 ID' : '没有匹配的模型,可直接输入 ID' }}
            </div>
            <button
              v-for="m in modelSuggestions"
              :key="m"
              type="button"
              class="mm-combo-item"
              :class="{ added: draft.models.includes(m) }"
              :disabled="draft.models.includes(m)"
              role="option"
              :aria-selected="m === modelNameInput"
              @mousedown.prevent
              @click="pickModelName(m)"
            >
              <span class="mm-combo-name">{{ m }}</span>
              <span v-if="draft.models.includes(m)" class="mm-combo-mark">已添加</span>
            </button>
          </div>
        </div>
        <button class="btn-solid" :disabled="!canAddModel" @click="confirmAddModel">添加</button>
        <button class="btn-outline" @click="cancelAddModel">取消</button>
      </div>

      <FelixHint v-if="!draft.models.length && !addingModel" scene="notes" title="添加第一个对话模型"
        detail="点击右上角「添加模型」，从服务返回的列表选择，或手动输入模型 ID。" />
      <div v-else class="model-table">
        <div class="model-thead">
          <span class="mt-col-name">模型名称</span>
          <span class="mt-col-num">输入上下文</span>
          <span class="mt-col-num">输出上限</span>
          <span class="mt-col-vision">图片</span>
          <span class="mt-col-ops">操作</span>
        </div>
        <div
          v-for="m in draft.models"
          :key="m"
          class="model-tr"
          :class="{ on: m === draft.defaultModel }"
        >
          <span class="mt-col-name" :title="m">
            {{ m }}
            <span v-if="m === draft.defaultModel" class="mt-default-tag">默认</span>
          </span>
          <span class="mt-col-num mt-val" :title="modelCtxHint(m)">{{ modelCtxLabel(m) }}</span>
          <span class="mt-col-num mt-val" title="输出 token 上限;未设置 = 不限制(请求不注入 max_tokens)">{{ outputLabel(m) }}</span>
          <span
            class="mt-col-vision mt-val"
            :title="draft.visionModels.includes(m) ? '已标记:该模型支持图片输入' : '未标记:该模型不支持图片输入'"
          >{{ draft.visionModels.includes(m) ? '✓' : '—' }}</span>
          <span class="mt-col-ops">
            <button
              class="icon-btn mt-btn"
              :title="`编辑模型 ${m}`"
              :aria-label="`编辑模型 ${m}`"
              @click="openEditModel(m)"
            >
              <EditIcon />
            </button>
            <button
              class="icon-btn mt-btn mt-del"
              :title="`删除模型 ${m}`"
              :aria-label="`删除模型 ${m}`"
              @click="removeModel(m)"
            >
              <XSmallIcon />
            </button>
          </span>
        </div>
      </div>
      <div v-if="draft.models.length" class="hint mt-1.5">
        点击编辑图标可修改模型名称、输入上下文、输出上限和图片支持
      </div>
    </SettingsGroup>
    <SettingsGroup title="对话与辅助模型" :icon="BotIcon">
      <div class="setting-row">
        <div class="setting-label">
          默认对话模型<small>新会话使用的模型</small>
        </div>
        <div class="setting-ctrl">
          <ModelPicker
            setting-label="默认对话模型"
            :model="draft.defaultModel"
            :model-options="draft.models"
            :thinking="draft.defaultThinking || 'off'"
            :on-load-caps="loadModelCaps"
            :on-select="(model, level) => selectModel('default', model, level)"
          />
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          标题生成模型<small>生成对话标题和摘要，建议选择低成本模型</small>
        </div>
        <div class="setting-ctrl">
          <ModelPicker
            setting-label="标题生成模型"
            empty-label="不生成，截取对话文本"
            :model="draft.titleModel"
            :model-options="draft.models"
            :thinking="draft.titleThinking || 'off'"
            :inherited-thinking="draft.titleThinking ? undefined : '默认'"
            :on-load-caps="loadModelCaps"
            :on-select="(model, level) => selectModel('title', model, level)"
          />
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          读图模型<small>当前模型无法读图时使用，仅列出支持图片输入的模型</small>
        </div>
        <div class="setting-ctrl">
          <ModelPicker
            setting-label="读图模型"
            empty-label="未配置读图模型"
            :model="draft.visionHelperModel"
            :model-options="draft.visionModels"
            :thinking="draft.visionHelperThinking || 'off'"
            :inherited-thinking="draft.visionHelperThinking ? undefined : '默认'"
            :on-load-caps="loadModelCaps"
            :on-select="(model, level) => selectModel('visionHelper', model, level)"
          />
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          协同 Agent 模型<small>协同 agent 使用的模型与思考强度；不选则跟随当前对话的模型与思考强度</small>
        </div>
        <div class="setting-ctrl">
          <ModelPicker
            setting-label="协同 Agent 模型"
            empty-label="跟随当前对话"
            :model="draft.collabModel"
            :model-options="draft.models"
            :thinking="draft.collabThinking || 'off'"
            :inherited-thinking="draft.collabThinking ? undefined : '跟随主对话'"
            :on-load-caps="loadModelCaps"
            :on-select="(model, level) => selectModel('collab', model, level)"
          />
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="上下文压缩" :icon="CompressIcon">
      <div class="setting-row">
        <div class="setting-label">
          压缩模型<small>所选模型的上下文窗口小于对话模型时，自动使用对话模型</small>
        </div>
        <div class="setting-ctrl">
          <ModelPicker
            setting-label="压缩模型"
            empty-label="跟随当前对话模型"
            :model="draft.compactModel"
            :model-options="draft.models"
            :thinking="draft.compactThinking || 'off'"
            :on-load-caps="loadModelCaps"
            :on-select="(model, level) => selectModel('compact', model, level)"
          />
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          压缩阈值<small>工具调用期间，上下文占用达到阈值时自动压缩旧消息</small>
        </div>
        <div class="setting-ctrl">
          <input
            type="range" min="0" max="100"
            :value="Math.round(draft.compressThreshold)"
            @input="setInput('compressThreshold', Number(($event.target as HTMLInputElement).value))"
            aria-label="压缩阈值"
          />
          <span class="slider-val">{{ Math.round(draft.compressThreshold) }}%</span>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="Loop 验收" :icon="CheckIcon">
      <div class="setting-row">
        <div class="setting-label">
          Loop 验收模型<small>独立检查成果，可运行命令、编写测试并调用 MCP，沿用对话工具权限。请选择支持工具调用的模型</small>
        </div>
        <div class="setting-ctrl">
          <ModelPicker
            setting-label="Loop 验收模型"
            empty-label="跟随当前对话模型"
            :model="draft.loopModel"
            :model-options="draft.models"
            :thinking="draft.loopThinking || 'off'"
            :inherited-thinking="draft.loopThinking ? undefined : '跟随对话'"
            :on-load-caps="loadModelCaps"
            :on-select="(model, level) => selectModel('loop', model, level)"
          />
        </div>
      </div>
    </SettingsGroup>

    <!-- 编辑模型(表格操作列的「编辑」入口) -->
    <Teleport to="#settings-overlay">
      <div v-if="modelEditOpen" class="overlay" style="z-index: 95" v-dismiss="closeEditModel">
        <div class="dialog model-dialog" @click.stop>
          <div class="dlg-head">
            <span class="dlg-title">
              <span class="mono">EDIT MODEL</span>
              编辑模型
            </span>
            <button class="icon-btn" aria-label="关闭" @click="closeEditModel">
              <XSmallIcon />
            </button>
          </div>
          <div class="dlg-body">
            <div class="dlg-section">
              <div class="dlg-label"><span class="section-no">01</span>模型名称</div>
              <input
                class="qs-input w100 mono"
                type="text"
                placeholder="例如 deepseek-flash"
                v-model="modelEditDraft.name"
                spellcheck="false"
                @keydown.enter.prevent="saveModelEdit"
              />
              <div class="dlg-label sub" style="margin-top: 6px">
                改名会同步默认模型、标题模型、图片支持与上下文/生成参数的引用
              </div>
            </div>
            <div class="dlg-section">
              <div class="dlg-label"><span class="section-no">02</span>上下文上限</div>
              <div class="model-edit-row">
                <label class="dlg-label sub" for="model-edit-input">最大输入</label>
                <input
                  id="model-edit-input"
                  class="qs-input mono"
                  type="text"
                  placeholder="留空 = 自动匹配"
                  v-model="modelEditDraft.input"
                  spellcheck="false"
                />
              </div>
              <div class="model-edit-row">
                <label class="dlg-label sub" for="model-edit-output">最大输出</label>
                <input
                  id="model-edit-output"
                  class="qs-input mono"
                  type="text"
                  placeholder="留空 = 不限制"
                  v-model="modelEditDraft.output"
                  spellcheck="false"
                />
              </div>
              <div class="dlg-label sub" style="margin-top: 6px">
                支持 128k / 1m 简写或具体 token 数;输入留空时按内置模型表自动匹配(未收录按 128K 估算)
              </div>
            </div>
            <div class="dlg-section">
              <div class="dlg-label"><span class="section-no">03</span>图片输入</div>
              <div class="setting-row">
                <div class="setting-label">
                  支持图片输入<small>开启后，图片附件会直接发送给该模型</small>
                </div>
                <label class="switch" title="点击切换">
                  <input type="checkbox" v-model="modelEditDraft.vision" aria-label="支持图片输入" />
                  <span></span>
                </label>
              </div>
            </div>
            <div v-if="modelEditErr" class="hint" style="color: var(--error); margin-bottom: 8px">{{ modelEditErr }}</div>
          </div>
          <div class="dlg-foot">
            <button class="btn-ghost" @click="closeEditModel">取消</button>
            <button class="btn-solid" @click="saveModelEdit">保存</button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>
