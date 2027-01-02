import { createApp } from 'vue';
import App from './App.vue';
import './styles/tailwind.css';
import './styles/theme.css';
import { initUIStore } from './utils/uiStore';
import { recordStartup } from './utils/perfProbe';
import { vDismiss } from './directives/overlayDismiss';

/**
 * 启动顺序:先把后端 UI 状态(localStorage 的替代)读入内存镜像,再挂载应用。
 * 这样组件 setup 里对 getItem 的同步读取就能拿到持久化值(侧栏宽度、对话索引等),
 * 避免「先按默认值渲染、拿到数据后再跳变」。initUIStore 内部吞掉所有错误
 * (后端不可用时回退 localStorage),因此不会卡住启动。
 */
async function bootstrap(): Promise<void> {
  const start = performance.now();
  try {
    await initUIStore();
  } catch {
    /* initUIStore 已内部兜底,这里只是双保险 */
  }
  /* 挂载前移除首屏骨架(index.html 里的静态外壳):Vue 的 mount 只往里追加节点,
   * 不清理容器原有内容,骨架不清掉会和真实界面叠在一起 */
  const storeReady = performance.now();
  document.getElementById('boot-skeleton')?.remove();
  createApp(App).directive('dismiss', vDismiss).mount('#root');
  recordStartup(start, storeReady, performance.now());
}

void bootstrap();
