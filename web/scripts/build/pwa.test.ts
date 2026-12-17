import { describe, expect, it, vi } from 'vitest'
import { entryVersion, workerSource } from './pwa.ts'

/** 在假的 ServiceWorkerGlobalScope 里执行生成的 sw.js。 */
function runWorker(src: string) {
  const self = new EventTarget() as EventTarget & Record<string, unknown>
  const handlers: string[] = []
  const add = self.addEventListener.bind(self)
  self.addEventListener = ((type: string, fn: EventListener) => {
    handlers.push(type)
    add(type, fn)
  }) as typeof self.addEventListener
  self.skipWaiting = vi.fn(async () => {})
  self.clients = { claim: vi.fn(async () => {}) }
  new Function('self', src)(self)
  return { self, handlers }
}

/** ExtendableEvent：waitUntil 收集 Promise。 */
function extendable(type: string) {
  const e = new Event(type) as Event & { waitUntil: (p: Promise<unknown>) => void; waited: Promise<unknown>[] }
  e.waited = []
  e.waitUntil = (p) => e.waited.push(p)
  return e
}

describe('workerSource：最小的 Service Worker（第 12.14 节，ADR-433）', () => {
  const src = workerSource('/assets/index-Abc123.js')

  it('不拦截请求、不使用缓存：只有 install、activate、message 三个事件', () => {
    const { handlers } = runWorker(src)
    expect(handlers.sort()).toEqual(['activate', 'install', 'message'])
    expect(src).not.toMatch(/caches|fetch/)
  })

  it('安装后立即接管（skipWaiting + clients.claim）：不会留下等待中的旧版本', async () => {
    const { self } = runWorker(src)
    const install = extendable('install')
    self.dispatchEvent(install)
    await Promise.all(install.waited)
    expect(self.skipWaiting).toHaveBeenCalledOnce()
    const activate = extendable('activate')
    self.dispatchEvent(activate)
    await Promise.all(activate.waited)
    expect((self.clients as { claim: () => void }).claim).toHaveBeenCalledOnce()
  })

  it("收到 'version' 时经 MessageChannel 回复构建版本；其他消息忽略", async () => {
    const { self } = runWorker(src)
    const ch = new MessageChannel()
    const got = new Promise((r) => {
      ch.port1.onmessage = (e) => r(e.data)
    })
    self.dispatchEvent(new MessageEvent('message', { data: 'version', ports: [ch.port2] }))
    self.dispatchEvent(new MessageEvent('message', { data: 'other', ports: [] }))
    await expect(got).resolves.toBe('/assets/index-Abc123.js')
    ch.port1.close()
  })

  it('版本按 JSON 字符串写入，不能注入代码', () => {
    expect(workerSource('a"b</script>')).toContain(JSON.stringify('a"b</script>'))
  })
})

describe('entryVersion：构建版本 = 入口脚本地址（base + 文件名，带内容哈希）', () => {
  it('取入口块，加上 base；与 index.html 中的 <script src> 一致', () => {
    const bundle = {
      'assets/LoginPage-x.js': { type: 'chunk', isEntry: false, fileName: 'assets/LoginPage-x.js' },
      'assets/index-Abc.js': { type: 'chunk', isEntry: true, fileName: 'assets/index-Abc.js' },
      'assets/index-Abc.css': { type: 'asset', fileName: 'assets/index-Abc.css' },
    }
    expect(entryVersion(bundle, '/')).toBe('/assets/index-Abc.js')
    expect(entryVersion(bundle, '/m/')).toBe('/m/assets/index-Abc.js')
  })
  it('没有入口块时报错（不能生成永远不变的 sw.js）', () => {
    expect(() => entryVersion({}, '/')).toThrow()
  })
})
