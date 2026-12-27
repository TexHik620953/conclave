import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { readFileSync } from 'node:fs'

const target = process.env.CONCLAVE_WEB_TARGET || 'http://127.0.0.1:8787'
const wsTarget = target.replace(/^http/, 'ws')

export default defineConfig({
  plugins: [vue(), {
    name: 'asset-licenses',
    generateBundle() {
      for (const [asset, pkg] of Object.entries({ inter: '@fontsource-variable/inter', lucide: '@lucide/vue' })) {
        this.emitFile({
          type: 'asset',
          fileName: `assets/${asset}-LICENSE.txt`,
          source: readFileSync(new URL(`./node_modules/${pkg}/LICENSE`, import.meta.url), 'utf8'),
        })
      }
    },
  }],
  build: {
    outDir: '../internal/web/dist',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': target,
      '/ws': { target: wsTarget, ws: true },
    },
  },
})
