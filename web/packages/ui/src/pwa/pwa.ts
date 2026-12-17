// 可安装应用（PWA，第 12.14 节，ADR-433）：安装入口与新版本提示的状态。
// 这部分随入口加载，必须很小（登录页脚本预算，第 12.2 节）：只记下浏览器的安装事件、保存状态。
// 其余（手工安装步骤与已安装的判断、Service Worker 注册与版本检查、标题栏颜色）在页面加载完 3 秒后
// 按需下载（register.ts 的 boot）。
import { useSyncExternalStore } from 'react'

/** 安装入口：prompt 浏览器可直接安装；ios / mac 给出手工步骤（分享 → 添加到主屏幕 / 文件 → 添加到程序坞）；null 不显示。 */
export type InstallMode = 'prompt' | 'ios' | 'mac' | null

export interface PwaState {
  install: InstallMode
  /** 手工安装步骤的说明是否打开 */
  guide: boolean
  /** 有新版本（刷新即可使用） */
  update: boolean
}

interface InstallPrompt extends Event {
  prompt(): Promise<unknown>
  readonly userChoice: Promise<{ outcome: string }>
}

const EMPTY: PwaState = { install: null, guide: false, update: false }
let state = EMPTY
let deferred: InstallPrompt | undefined
const subs = new Set<() => void>()

export function pwaState(): PwaState {
  return state
}

export function setPwa(patch: Partial<PwaState>): void {
  state = { ...state, ...patch }
  for (const f of subs) f()
}

export function subscribePwa(f: () => void): () => void {
  subs.add(f)
  return () => {
    subs.delete(f)
  }
}

/** 测试用：回到初始状态。 */
export function resetPwa(): void {
  state = EMPTY
  deferred = undefined
}

/** 记下 Chromium 的安装事件，拦下浏览器自带的安装小横幅（改由菜单里的入口发起）。 */
export function capturePwa(target: EventTarget): void {
  target.addEventListener('beforeinstallprompt', (e) => {
    e.preventDefault()
    deferred = e as InstallPrompt
    setPwa({ install: 'prompt' })
  })
}

/** 菜单里的 "安装到桌面"：能直接安装就调起浏览器的对话框（返回是否安装），否则打开手工步骤。 */
export async function requestInstall(): Promise<boolean> {
  const e = deferred
  deferred = undefined
  if (!e) {
    if (state.install) setPwa({ guide: true })
    return false
  }
  setPwa({ install: null })
  await e.prompt()
  return (await e.userChoice).outcome === 'accepted'
}

/** 入口调用：记下安装事件；页面加载完 3 秒后再按需下载其余部分并注册 Service Worker（scope 内的 sw.js）。 */
export function startPwa(sw: string, scope: string): void {
  capturePwa(window)
  window.addEventListener('load', () =>
    setTimeout(() => void import('./register.ts').then((m) => m.boot(sw, scope)), 3000),
  )
}

/** React：订阅状态（服务端渲染与测试时为初始状态）。 */
export function usePwa(): PwaState {
  return useSyncExternalStore(subscribePwa, pwaState, pwaState)
}
