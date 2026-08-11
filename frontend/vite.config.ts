import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

export default defineConfig({
  plugins: [vue()],
  // Wails 通过 embed FS 加载产物,必须使用相对路径
  base: './',
  build: {
    outDir: 'dist',
  },
  server: {
    port: 5173,
    open: false,
  },
});
