import { fileURLToPath } from 'node:url'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// MCP Apps 独立页面（规格第 12.8 节）：打包为单个 IIFE 脚本与一个样式文件，服务端（internal/web/mcpapp.go）
// 把二者内联进 ui:// 资源的 HTML（宿主的沙箱 iframe 不能加载站点资源）。输出到 internal/web/mcpapp，
// 与 internal/web/dist 分开，console 构建清空 dist 时不受影响；文件名固定，不清空目录（保留 .keep 占位文件）。
const outDir = fileURLToPath(new URL('../../../internal/web/mcpapp', import.meta.url))

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { '@zeokeel/dsl-editor': fileURLToPath(new URL('../dsl-editor/src/stub.tsx', import.meta.url)) },
  },
  define: { 'process.env.NODE_ENV': JSON.stringify('production') },
  build: {
    outDir,
    emptyOutDir: false,
    sourcemap: false,
    chunkSizeWarningLimit: 4096,
    cssCodeSplit: false,
    lib: {
      entry: fileURLToPath(new URL('./src/mcpapp/main.tsx', import.meta.url)),
      formats: ['iife'],
      name: 'ZeoKeelMcpApp',
      fileName: () => 'mcpapp.js',
      cssFileName: 'mcpapp',
    },
  },
})
