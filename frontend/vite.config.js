import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

// Builds straight into ../web, which is exactly what the Go backend
// builds into the program (web.go; --web web serves it as is) -- no change to the
// deployment story, just what produces that directory's contents.
// See docs/ARCHITECTURE.md and docs/DEPLOYMENT.md.
export default defineConfig({
  plugins: [vue()],
  build: {
    outDir: '../web',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:7262',
    },
  },
})
