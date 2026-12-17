import type { Plugin } from 'vite'

// 可安装应用（PWA，第 12.14 节，ADR-433）：构建时生成最小的 Service Worker（sw.js，放在 base 下，作用域即本端）。
// 它不拦截请求、不缓存任何内容（不做离线），只用来满足浏览器的安装条件、发现新版本：
// - 内容里写入本次构建的版本（入口脚本地址，带内容哈希），每次发布都会变化，浏览器据此安装新的 Service Worker；
// - 安装后立即接管（skipWaiting + clients.claim），不会留下等待中的旧版本，也就没有旧版本被缓存住的问题；
// - 页面问它 'version' 时回复版本，页面发现与自己不同即提示 "有新版本，刷新"（packages/ui/src/pwa/register.ts）。
// internal/web 对 sw.js 返回 Cache-Control: no-cache；页面注册时 updateViaCache: 'none'。

/** sw.js 的内容。 */
export function workerSource(version: string): string {
  return `// ZeoKeel Service Worker：不拦截请求、不缓存（第 12.14 节）。版本随每次构建变化。
const VERSION = ${JSON.stringify(version)}
self.addEventListener('install', (e) => e.waitUntil(self.skipWaiting()))
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()))
self.addEventListener('message', (e) => {
  if (e.data === 'version' && e.ports[0]) e.ports[0].postMessage(VERSION)
})
`
}

interface BundleItem {
  type: string
  isEntry?: boolean
  fileName: string
}

/** 构建版本：入口块的地址（base + 文件名），与 index.html 中入口 <script src> 相同。 */
export function entryVersion(bundle: Record<string, BundleItem>, base: string): string {
  const entry = Object.values(bundle).find((c) => c.type === 'chunk' && c.isEntry)
  if (!entry) throw new Error('pwa: 构建产物中没有入口脚本，无法生成 sw.js')
  return base + entry.fileName
}

/** vite 插件：生成 sw.js。 */
export function serviceWorker(): Plugin {
  let base = '/'
  return {
    name: 'zeokeel-service-worker',
    apply: 'build',
    configResolved(config) {
      base = config.base
    },
    generateBundle(_opts, bundle) {
      this.emitFile({
        type: 'asset',
        fileName: 'sw.js',
        source: workerSource(entryVersion(bundle as unknown as Record<string, BundleItem>, base)),
      })
    },
  }
}
