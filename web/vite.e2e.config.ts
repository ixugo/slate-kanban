import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import path from 'node:path'
import { defineConfig } from 'vite'

/** Playwright 跑输入法测试时用的 Vite 入口，只打开 e2e/ime.html */
export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { '@': path.resolve(import.meta.dirname, './src') },
  },
  root: import.meta.dirname,
  publicDir: 'public',
  build: {
    rollupOptions: {
      input: path.resolve(import.meta.dirname, 'e2e/ime.html'),
    },
  },
  server: {
    host: '127.0.0.1',
    port: 5199,
    strictPort: true,
  },
})