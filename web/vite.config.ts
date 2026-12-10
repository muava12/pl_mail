import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The Go server reads .vite/manifest.json to find the entry bundle and its CSS,
// so the hashed file names never have to be hard-coded on the server side.
export default defineConfig({
  plugins: [react()],
  build: {
    manifest: true,
    outDir: 'dist',
    emptyOutDir: true,
  },
})
