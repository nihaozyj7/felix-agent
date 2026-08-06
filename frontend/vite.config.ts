import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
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
