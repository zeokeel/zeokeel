import { beforeEach, describe, expect, it, vi } from 'vitest'
import { darkTokens, tokens } from '../theme/tokens.ts'
import { pwaState, resetPwa, setPwa } from './pwa.ts'
import {
  applyThemeColor,
  detectInstall,
  installGuide,
  registerWorker,
  type WorkerDeps,
  workerVersion,
} from './register.ts'

/** 假的 Service Worker：收到 'version' 时经 MessageChannel 回复自己的构建版本。 */
function fakeWorker(version: string) {
  return {
    postMessage: vi.fn((msg: unknown, ports: MessagePort[]) => {
      if (msg === 'version') ports[0]?.postMessage(version)
    }),
  }
}

function setup(page = '/assets/index-aaa.js') {
  const container = new EventTarget() as EventTarget & {
    controller: ReturnType<typeof fakeWorker> | null
    register: ReturnType<typeof vi.fn>
  }
  const reg = { update: vi.fn(async () => {}) }
  container.controller = fakeWorker(page)
  container.register = vi.fn(async () => reg)
  const doc = new EventTarget() as EventTarget & { visibilityState: string }
  doc.visibilityState = 'visible'
  const timers: Array<() => void> = []
  const deps: WorkerDeps = {
    container: container as unknown as ServiceWorkerContainer,
    doc: doc as unknown as Document,
    page,
    every: (fn) => timers.push(fn),
  }
  return { container, reg, doc, deps, timers }
}

const tick = () => new Promise((r) => setTimeout(r, 10))

beforeEach(() => resetPwa())

describe('registerWorker：注册 Service Worker 并在新版本发布后提示刷新', () => {
  it('注册时不使用 HTTP 缓存（updateViaCache: none），作用域为本端', async () => {
    const s = setup()
    await registerWorker('/m/sw.js', '/m/', s.deps)
    expect(s.container.register).toHaveBeenCalledWith('/m/sw.js', { scope: '/m/', updateViaCache: 'none' })
  })

  it('新的 Service Worker 接管页面且版本与本页不同：提示有新版本', async () => {
    const s = setup()
    await registerWorker('/sw.js', '/', s.deps)
    s.container.controller = fakeWorker('/assets/index-bbb.js')
    s.container.dispatchEvent(new Event('controllerchange'))
    await tick()
    expect(pwaState().update).toBe(true)
  })

  it('首次安装或页面本身已是新版本（接管后版本相同）：不提示', async () => {
    const s = setup()
    await registerWorker('/sw.js', '/', s.deps)
    s.container.dispatchEvent(new Event('controllerchange'))
    await tick()
    expect(pwaState().update).toBe(false)
  })

  it('页面回到前台与定时检查更新；检查失败（离线）不报错', async () => {
    const s = setup()
    s.reg.update.mockRejectedValueOnce(new Error('offline'))
    await registerWorker('/sw.js', '/', s.deps)
    s.doc.dispatchEvent(new Event('visibilitychange'))
    s.doc.visibilityState = 'hidden'
    s.doc.dispatchEvent(new Event('visibilitychange'))
    expect(s.reg.update).toHaveBeenCalledTimes(1)
    s.timers[0]?.()
    expect(s.reg.update).toHaveBeenCalledTimes(2)
    await tick()
  })

  it('注册失败（开发服务器没有 sw.js、浏览器禁用）时静默放弃', async () => {
    const s = setup()
    s.container.register.mockRejectedValueOnce(new Error('404'))
    await expect(registerWorker('/sw.js', '/', s.deps)).resolves.toBeUndefined()
  })
})

describe('workerVersion：本页的构建版本即入口脚本地址（带内容哈希）', () => {
  it('取 type=module 的入口脚本 src', () => {
    const doc = {
      querySelector: (sel: string) =>
        sel === 'script[type="module"][src]' ? { getAttribute: () => '/m/assets/index-Abc.js' } : null,
    } as unknown as Document
    expect(workerVersion(doc)).toBe('/m/assets/index-Abc.js')
    expect(workerVersion({ querySelector: () => null } as unknown as Document)).toBe('')
  })
})

describe('applyThemeColor：独立窗口的标题栏颜色跟随界面明暗（个人偏好可能与系统不同）', () => {
  function fakeDoc(scheme?: string) {
    const metas = [0, 1].map(() => {
      const attrs: Record<string, string> = { content: '#000000' }
      return { setAttribute: (k: string, v: string) => (attrs[k] = v), attrs }
    })
    const doc = {
      documentElement: { dataset: scheme ? { zkScheme: scheme } : {} },
      querySelectorAll: (sel: string) => (sel === 'meta[name="theme-color"]' ? metas : []),
    } as unknown as Document
    return { doc, metas }
  }
  it('深色界面用深色容器底色，浅色用浅色；两条（按系统明暗的）meta 都改', () => {
    const dark = fakeDoc('dark')
    applyThemeColor(dark.doc)
    expect(dark.metas.map((m) => m.attrs.content)).toEqual([darkTokens.color.bgContainer, darkTokens.color.bgContainer])
    const light = fakeDoc('light')
    applyThemeColor(light.doc)
    expect(light.metas[1]?.attrs.content).toBe(tokens.color.bgContainer)
  })
  it('还没确定明暗（登录页前）时保留 index.html 中按系统明暗的取值', () => {
    const none = fakeDoc()
    applyThemeColor(none.doc)
    expect(none.metas[0]?.attrs.content).toBe('#000000')
  })
})

const CHROME =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36'
const IPHONE =
  'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1'
const MAC_SAFARI =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15'
const MAC_SAFARI_16 =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.6 Safari/605.1.15'
const FIREFOX = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0'

describe('installGuide：浏览器没有安装接口时给出手工步骤', () => {
  it('iPhone / iPad 的 Safari：分享 → 添加到主屏幕；iPad 桌面模式（Mac UA + 触屏）同样', () => {
    expect(installGuide(IPHONE, false)).toBe('ios')
    expect(installGuide(MAC_SAFARI, true)).toBe('ios')
  })
  it('微信、企业微信、钉钉、飞书的内置浏览器不能添加到主屏幕：不显示', () => {
    expect(installGuide(`${IPHONE} MicroMessenger/8.0.50`, false)).toBeNull()
    expect(installGuide(`${IPHONE} wxwork/4.1`, false)).toBeNull()
  })
  it('Mac 上的 Safari 17 及以后：文件 → 添加到程序坞；更早的版本、Firefox、Chrome 不显示', () => {
    expect(installGuide(MAC_SAFARI, false)).toBe('mac')
    expect(installGuide(MAC_SAFARI_16, false)).toBeNull()
    expect(installGuide(FIREFOX, false)).toBeNull()
    expect(installGuide(CHROME, false)).toBeNull()
  })
})

describe('detectInstall：按需加载后补上手工步骤与已安装的判断', () => {
  const env = (ua: string, standalone = false) => ({ target: new EventTarget(), ua, touch: false, standalone })
  it('iPhone Safari：出现 "添加到主屏幕"；已从主屏幕打开（独立窗口）时不出现', () => {
    detectInstall(env(IPHONE))
    expect(pwaState().install).toBe('ios')
    resetPwa()
    setPwa({ install: 'prompt' })
    detectInstall(env(CHROME, true))
    expect(pwaState().install).toBeNull()
  })
  it('已收到浏览器的安装事件时保持直接安装；安装完成（appinstalled）后入口消失', () => {
    setPwa({ install: 'prompt' })
    const e = env(MAC_SAFARI)
    detectInstall(e)
    expect(pwaState().install).toBe('prompt')
    e.target.dispatchEvent(new Event('appinstalled'))
    expect(pwaState().install).toBeNull()
  })
})
