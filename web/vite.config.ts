import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  server: { proxy: { '/api': process.env.SUPER_NGP_API || 'http://127.0.0.1:8080' } },
  build: {
    rollupOptions: {
      output: {
        manualChunks: {
          arco: [
            '@arco-design/web-react/es/Table',
            '@arco-design/web-react/es/Drawer',
            '@arco-design/web-react/es/Modal',
          ],
        },
      },
    },
  },
})
