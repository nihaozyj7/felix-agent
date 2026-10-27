import { createApp } from 'vue';
import App from './App.vue';
import './styles/tailwind.css';
import './styles/theme.css';
import { initUIStore } from './utils/uiStore';

/**
 * 启动顺序:先把后端 UI 状态(localStorage 的替代)读入内存镜像,再挂载应用。
 * 这样组件 setup 里对 getItem 的同步读取就能拿到持久化值(侧栏宽度、对话索引等),
 * 避免「先按默认值渲染、拿到数据后再跳变」。initUIStore 内部吞掉所有错误
 * (后端不可用时回退 localStorage),因此不会卡住启动。
 */
async function bootstrap(): Promise<void> {
  try {
    await initUIStore();
  } catch {
    /* initUIStore 已内部兜底,这里只是双保险 */
  }
  createApp(App).mount('#root');
}

void bootstrap();
