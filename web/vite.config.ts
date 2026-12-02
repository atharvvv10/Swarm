import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The coordinator serves the built frontend in production. During development
// Vite proxies API and WebSocket traffic to the Go process.
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true },
      '/ws': { target: 'ws://127.0.0.1:8080', ws: true },
    },
  },
  build: { outDir: 'dist', sourcemap: true },
})
