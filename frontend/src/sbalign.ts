/**
 * 状态栏对齐探针的挂载入口(临时,配合 frontend/sbalign.html;
 * 只被 scripts/e2e-statusbar-align.mjs 使用,不是应用入口)。
 *
 * 为什么需要它:状态栏每个条目都是「图标 + 数字 + 中文标签」三件套,
 * 三者的墨迹中心能不能落在同一条水平线上,靠 CSS 猜(几何居中 + 1px 文字补偿)
 * 会反复出错。这里把组件单独渲染出来,让脚本用 canvas 度量文字墨迹、
 * 用 getBoundingClientRect 量图标墨迹,直接算出每条目的像素偏差。
 */
import { createApp, h } from 'vue';
import './styles/tailwind.css';
import './styles/theme.css';
import StatusBar from './components/StatusBar.vue';
import type { WailsBgTask, WailsPlanSnapshot } from './wails.d';
import type { ConversationUsage } from './types';

const usage: ConversationUsage = {
  inputTokens: 128400,
  outputTokens: 22300,
  cacheHitTokens: 68000,
  thinkingTokens: 1200,
  lastInputTokens: 96500,
};

const plan: WailsPlanSnapshot = {
  exists: true,
  path: 'C:\\tmp\\plan.md',
  goal: '对齐探针',
  assume: '',
  unverified: '',
  tasks: [
    { id: 'R1', text: 'a', verify: '', dep: '', done: true },
    { id: 'R2', text: 'b', verify: '', dep: '', done: true },
    { id: 'R3', text: 'c', verify: '', dep: '', done: true },
    { id: 'R4', text: 'd', verify: '', dep: '', done: true },
    { id: 'R5', text: 'e', verify: '', dep: '', done: true },
    { id: 'R6', text: 'f', verify: '', dep: '', done: false },
  ],
  done: 5,
  error: '',
};

const bgTasks: WailsBgTask[] = [
  { id: 't1', command: 'npm run dev', pid: 4321, running: true, exitCode: 0, startedMs: Date.now() - 60000, status: '运行中' },
];

/* ?only=collab,plan,bg,usage 可只渲染部分指示器/用量区(默认全给):
 * 用来复现「只有某个指示器时」的状态栏形态(比如只有 plan.md 时指示器区前面不该有孤线)。 */
const only = (new URLSearchParams(location.search).get('only') || 'collab,plan,bg,usage')
  .split(',')
  .map((s) => s.trim())
  .filter(Boolean);
const withUsage = only.includes('usage');

const app = createApp({
  render: () =>
    h(StatusBar, {
      model: 'deepseek-chat',
      messageCount: 128,
      group: '临时对话',
      hasConversation: true,
      workspace: 'C:\\Users\\Easecat\\Desktop\\Projects\\bee-llm-chat',
      usage: withUsage ? usage : undefined,
      modelContexts: { 'deepseek-chat': { input: 262144, output: 8192 } },
      compressThreshold: 80,
      onOpenWorkspace: () => {},
      plan: only.includes('plan') ? plan : null,
      bgTasks: only.includes('bg') ? bgTasks : [],
      bgRunningCount: 1,
      collabTotal: only.includes('collab') ? 2 : 0,
      collabLive: 1,
    }),
});

app.mount('#app');
