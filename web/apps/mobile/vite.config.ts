import { fileURLToPath } from 'node:url'
import babel from '@rolldown/plugin-babel'
import react, { reactCompilerPreset } from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
// 品牌资源（favicon/icons/splash/manifest 与 %BRAND_NAME%）来自品牌源 brands/<brand>/ 与 CMake 构建产物 build/brand/<brand>/（brands/README.md）
import { brandPlugin } from '../../scripts/build/brand.ts'
// 构建时 gzip 预压缩与桌面端共用（第 12.2 节）
import { precompress } from '../../scripts/build/precompress.ts'
// sw.js（可安装应用，第 12.14 节）与桌面端共用生成器；作用域 /m/
import { serviceWorker } from '../../scripts/build/pwa.ts'

// 移动端 H5（规格第 12.6 节）与桌面端一样由 Go embed 打包（第 12.2 节）：输出到 internal/web/dist/m，
// 站点路径前缀 /m/。桌面端构建会清空 internal/web/dist，因此 turbo.json 让本包在 @zeokeel/console#build 之后构建。
export const BASE = '/m/'
const outDir = fileURLToPath(new URL('../../../internal/web/dist/m', import.meta.url))

// 共享包（@zeokeel/renderer 等）只有单一入口，入口同时导出桌面端组件（antd、ECharts、TanStack Table）。
// 移动端只用其中与界面无关的纯函数：把这些模块声明为无副作用，未使用的桌面端组件在打包时被摇树移除。
const PURE_MODULES =
  /\/packages\/(renderer|jsonforms-antd|ui|schema-types)\/src\/|\/node_modules\/(antd|@ant-design\/[^/]+|echarts|zrender|@tanstack\/react-table|@tanstack\/table-core|@jsonforms\/react)\//

export default defineConfig({
  base: BASE,
  // 共享包 @zeokeel/brand 读取构建期生成的 brand.gen.json，开发服务器允许访问 web/ 之外（品牌源与构建产物）
  server: { fs: { allow: [fileURLToPath(new URL('../../..', import.meta.url))] } },
  plugins: [
    brandPlugin({ app: 'mobile' }),
    react(),
    babel({ presets: [reactCompilerPreset()] }),
    serviceWorker(),
    precompress(),
  ],
  // 移动端不显示 DSL 编辑器：替换为桩，不打包 Monaco（见 packages/dsl-editor/src/stub.tsx）
  resolve: {
    alias: { '@zeokeel/dsl-editor': fileURLToPath(new URL('../../packages/dsl-editor/src/stub.tsx', import.meta.url)) },
  },
  build: {
    outDir,
    // 只清空 dist/m，不影响桌面端产物与 .keep 占位文件
    emptyOutDir: true,
    // script-src 'self'：不内联任何脚本（第 16.2 节）
    assetsInlineLimit: (file) => (file.endsWith('.js') ? false : undefined),
    modulePreload: { polyfill: false },
    sourcemap: false,
    chunkSizeWarningLimit: 4096,
    rolldownOptions: {
      treeshake: {
        moduleSideEffects: (id: string) => !(PURE_MODULES.test(id) && !id.endsWith('.css')),
      },
    },
  },
})
