// Service Worker 的注册与新版本检查（第 12.14 节，ADR-433）。页面加载完、空闲后由 startPwa 按需下载，不进首屏。
//
// sw.js 不拦截请求、不缓存任何内容（构建时生成，见 web/scripts/build/pwa.ts）：安装即 skipWaiting + clients.claim，
// 因而不会有"旧版本被缓存住"的问题。新版本发布后，浏览器在导航、回到前台或定时检查时取到内容不同的 sw.js，
// 新的 Service Worker 接管本页（controllerchange）；它报告的构建版本与本页不同，说明本页是旧版本，提示刷新。
import { darkTokens, tokens } from '../theme/tokens.ts'
import { pwaState, setPwa } from './pwa.ts'

export interface WorkerDeps {
  container: ServiceWorkerContainer
  doc: Document
  /** 本页的构建版本 */
  page: string
  /** 定时执行（每 30 分钟） */
  every: (fn: () => void) => void
}

/** 本页的构建版本：入口脚本地址（文件名带内容哈希，任何代码改动都会改变它；sw.js 中的 VERSION 与之对应）。 */
export function workerVersion(doc: Document): string {
  return doc.querySelector('script[type="module"][src]')?.getAttribute('src') ?? ''
}

/** 向当前控制本页的 Service Worker 询问构建版本。 */
function askVersion(container: ServiceWorkerContainer): Promise<string> {
  return new Promise((resolve) => {
    const c = container.controller
    if (!c) return resolve('')
    const ch = new MessageChannel()
    ch.port1.onmessage = (e) => {
      ch.port1.close()
      resolve(typeof e.data === 'string' ? e.data : '')
    }
    c.postMessage('version', [ch.port2])
  })
}

export async function registerWorker(url: string, scope: string, deps?: WorkerDeps): Promise<void> {
  const d = deps ?? {
    container: navigator.serviceWorker,
    doc: document,
    page: workerVersion(document),
    every: (fn: () => void) => setInterval(fn, 30 * 60_000),
  }
  let reg: ServiceWorkerRegistration
  try {
    reg = await d.container.register(url, { scope, updateViaCache: 'none' })
  } catch {
    return // 开发服务器没有 sw.js、浏览器禁用等：只是不能安装与提示更新，不影响使用
  }
  d.container.addEventListener('controllerchange', () => {
    void askVersion(d.container).then((v) => {
      if (v && d.page && v !== d.page) setPwa({ update: true })
    })
  })
  const check = () => void reg.update().catch(() => {})
  d.doc.addEventListener('visibilitychange', () => {
    if (d.doc.visibilityState === 'visible') check()
  })
  d.every(check)
}

/**
 * 独立窗口的标题栏颜色（meta theme-color）跟随界面实际的明暗（<html data-zk-scheme>，个人偏好可能与系统不同）；
 * 还没确定明暗时保留 index.html 中按系统明暗（media）给出的取值。
 */
export function applyThemeColor(doc: Document): void {
  const scheme = doc.documentElement.dataset.zkScheme
  const c = scheme === 'dark' ? darkTokens.color.bgContainer : scheme === 'light' ? tokens.color.bgContainer : ''
  if (!c) return
  for (const m of doc.querySelectorAll('meta[name="theme-color"]')) m.setAttribute('content', c)
}

/**
 * 浏览器不提供安装接口、但用户可以手工安装时给出哪种步骤：iPhone / iPad（含 iPad 的桌面模式）为 ios，
 * Mac 上的 Safari 17 起为 mac；微信、企业微信、钉钉、飞书的内置浏览器不能添加到主屏幕，不显示。
 */
export function installGuide(ua: string, touch: boolean): 'ios' | 'mac' | null {
  if (/MicroMessenger|wxwork|DingTalk|Lark|Feishu/i.test(ua)) return null
  if (/iPhone|iPad|iPod/.test(ua) || (touch && /Macintosh/.test(ua))) return 'ios'
  const v = /Macintosh.*Version\/(\d+).*Safari/.exec(ua)
  return v && !/Chrom|Edg|Firefox/.test(ua) && Number(v[1]) >= 17 ? 'mac' : null
}

export interface InstallEnv {
  /** 接收 appinstalled 的对象（window） */
  target: EventTarget
  ua: string
  /** 触屏（区分 iPad 的桌面模式与 Mac） */
  touch: boolean
  /** 已以独立窗口打开（已安装） */
  standalone: boolean
}

/** 补上手工安装步骤与已安装的判断：已安装不显示入口；没有浏览器安装事件时按 User-Agent 给出手工步骤。 */
export function detectInstall(env: InstallEnv): void {
  if (env.standalone) setPwa({ install: null })
  else if (!pwaState().install) {
    const g = installGuide(env.ua, env.touch)
    if (g) setPwa({ install: g })
  }
  env.target.addEventListener('appinstalled', () => setPwa({ install: null }))
}

/** startPwa 按需加载后的入口：安装入口的判断、标题栏颜色跟随明暗、注册 Service Worker。 */
export function boot(url: string, scope: string): void {
  detectInstall({
    target: window,
    ua: navigator.userAgent,
    touch: navigator.maxTouchPoints > 1,
    standalone:
      matchMedia('(display-mode: standalone)').matches || (navigator as { standalone?: boolean }).standalone === true,
  })
  applyThemeColor(document)
  new MutationObserver(() => applyThemeColor(document)).observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['data-zk-scheme'],
  })
  if ('serviceWorker' in navigator) void registerWorker(url, scope)
}
