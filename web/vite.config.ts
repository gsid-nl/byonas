import { fileURLToPath, URL } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

// During development byonas-web runs on its own (go run ./cmd/byonas-web) and
// Vite sends /api there. In a build, byonas-web serves dist/ itself.
export default defineConfig({
  plugins: [vue(), tailwindcss()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  server: {
    port: 5203,
    proxy: { '/api': 'http://127.0.0.1:8090' },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
})
