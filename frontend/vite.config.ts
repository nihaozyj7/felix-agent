import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  // Wails 通过 embed FS 加载产物,必须使用相对路径
  base: './',
  build: {
    outDir: 'dist',
    /* lightningcss 对含 color-mix + @layer 的产物压缩存在解析 bug
     * (误报 Unknown at rule: @keyframes),改用 esbuild 压缩 CSS */
    cssMinify: 'esbuild',
  },
  server: {
    port: 5173,
    open: false,
  },
});
