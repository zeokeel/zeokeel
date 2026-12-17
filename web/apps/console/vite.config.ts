import { writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import babel from '@rolldown/plugin-babel'
import react, { reactCompilerPreset } from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'
import { brandPlugin } from '../../scripts/build/brand.ts'
import { precompress } from '../../scripts/build/precompress.ts'
import { serviceWorker } from '../../scripts/build/pwa.ts'

// 构建产物输出到 internal/web/dist，由 Go embed 打包进二进制（规格第 12.2 节）。
const outDir = fileURLToPath(new URL('../../../internal/web/dist', import.meta.url))

// 每次构建清空 outDir 后写回占位文件 .keep：Go 的 //go:embed all:dist 要求目录非空，未构建前端时也能编译。
function keepPlaceholder(): Plugin {
  return {
    name: 'zeokeel-keep-placeholder',
    apply: 'build',
    closeBundle() {
      writeFileSync(`${outDir}/.keep`, '')
    },
  }
}

// monaco-yaml 依赖的 monaco-worker-manager 以 monaco-editor/esm/vs/... 引用 worker，
// 而 monaco-editor 0.58 的 exports 把 "./*" 映射到 esm/vs/*，需要把旧路径指回实际文件。
const monacoVs = fileURLToPath(new URL('../../packages/dsl-editor/node_modules/monaco-editor/esm/vs/', import.meta.url))

// 共享包（@zeokeel/renderer 等）只有单一入口，入口同时导出表单、表格、仪表盘、设计器等重型组件（ajv、yaml、CEL、xyflow）。
// 把这些包的源码声明为无副作用：入口只引用 RendererProvider 之类的轻量导出时，未使用的组件连同其依赖被摇树移除，
// 不进入首屏（第 12.2 节）；样式文件仍保留副作用。与移动端 vite.config.ts 的做法一致。
const PURE_MODULES = /\/packages\/(renderer|jsonforms-antd|ui|schema-types|designer|api-client|i18n)\/src\//

export default defineConfig({
  resolve: {
    alias: [{ find: /^monaco-editor\/esm\/vs\/(.*)$/, replacement: `${monacoVs}$1` }],
  },
  // 预压缩跳过 m/：移动端在桌面端之后构建，由它自己的构建压缩
  // serviceWorker：生成 sw.js（可安装应用，第 12.14 节）
  // 品牌资源（favicon/icons/manifest 与 %BRAND_NAME%）来自品牌源 brands/<brand>/ 与 CMake 构建产物 build/brand/<brand>/（brands/README.md）
  server: { fs: { allow: [fileURLToPath(new URL('../../..', import.meta.url))] } },
  plugins: [
    brandPlugin({ app: 'console' }),
    react(),
    babel({ presets: [reactCompilerPreset()] }),
    keepPlaceholder(),
    serviceWorker(),
    precompress({ skip: ['m'] }),
  ],
  build: {
    outDir,
    emptyOutDir: true,
    // script-src 'self'：不内联任何脚本（第 16.2 节）
    assetsInlineLimit: (file) => (file.endsWith('.js') ? false : undefined),
    modulePreload: { polyfill: false },
    sourcemap: false,
    chunkSizeWarningLimit: 4096,
    // 不设手工分块（codeSplitting.groups）：实测 vendor-react 分组让首屏拆成 49 个文件且 gzip 后更大（+32 KB），
    // vendor-antd 分组把只在按需页面使用的 antd 组件拉进首屏（+420 KB）。按路由 lazy + 自动分块即可（ADR）。
    rolldownOptions: {
      treeshake: {
        moduleSideEffects: (id: string) => !(PURE_MODULES.test(id) && !id.endsWith('.css')),
      },
    },
  },
  worker: { format: 'es' },
})
