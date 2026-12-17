/**
 * 应用站点的环境（第 12.12 节、第 10.11 节）：测试版站点 /t/<key>/（移动端 /m/t/<key>/）的全部能力调用都带
 * `ZeoKeel-Env: test`；测试版中应用管理员选择的角色视角带 `ZeoKeel-Act-As`（第 6.20.3 节）。
 */

import { brandIds } from '@zeokeel/brand'
export type SiteEnvName = 'prod' | 'test'

export interface SiteEnv {
  env: SiteEnvName
  /** 站点所属应用；不在应用站点中时省略。 */
  app?: string
}

const SITE_PATH = /^(?:\/m)?\/([at])\/([^/?#]+)/

/** 按站点前缀判断环境：/t/<key>、/m/t/<key> 为测试版；其余（含 /a/<key>）为正式版。 */
export function siteEnvFromPath(pathname: string): SiteEnv {
  const m = SITE_PATH.exec(pathname)
  if (!m?.[2]) return { env: 'prod' }
  return { env: m[1] === 't' ? 'test' : 'prod', app: decodeURIComponent(m[2]) }
}

/** 当前页面的站点环境（无 location 时为正式版）。 */
export function currentSiteEnv(): SiteEnv {
  const loc = (globalThis as { location?: { pathname?: string } }).location
  return siteEnvFromPath(loc?.pathname ?? '')
}

type Listener = () => void

/** 角色视角：按应用保存（本标签页内有效，刷新后保留）。 */
export interface ActAsStore {
  get(app: string): string | undefined
  set(app: string, role: string | undefined): void
  subscribe(fn: Listener): () => void
  clear(): void
}

const STORAGE_PREFIX = 'zeokeel.actAs:'

function storage(): Storage | undefined {
  try {
    return (globalThis as { sessionStorage?: Storage }).sessionStorage
  } catch {
    return undefined
  }
}

function createActAsStore(): ActAsStore {
  const mem = new Map<string, string>()
  const listeners = new Set<Listener>()
  return {
    get(app) {
      return mem.get(app) ?? storage()?.getItem(STORAGE_PREFIX + app) ?? undefined
    },
    set(app, role) {
      const s = storage()
      if (role) {
        mem.set(app, role)
        s?.setItem(STORAGE_PREFIX + app, role)
      } else {
        mem.delete(app)
        s?.removeItem(STORAGE_PREFIX + app)
      }
      for (const fn of listeners) fn()
    },
    subscribe(fn) {
      listeners.add(fn)
      return () => listeners.delete(fn)
    },
    clear() {
      const s = storage()
      for (const app of mem.keys()) s?.removeItem(STORAGE_PREFIX + app)
      mem.clear()
    },
  }
}

export const actAsStore: ActAsStore = createActAsStore()

/**
 * 站点环境对应的请求头。scope 是能力 ID 或应用 key：测试版中一律带 ZeoKeel-Env（平台能力忽略它）；
 * 角色视角只用于本应用的能力（scope 为应用 key 或以 "<key>." 开头）。
 */
export function siteHeaders(site: SiteEnv, scope?: string): Record<string, string> {
  if (site.env !== 'test') return {}
  const h: Record<string, string> = { [brandIds.envHeader]: 'test' }
  const app = site.app
  const own = app !== undefined && (scope === undefined || scope === app || scope.startsWith(`${app}.`))
  // scope 为空串：调用方要求以本人身份调用（CallOptions.actAs = false）
  const role = own ? actAsStore.get(app) : undefined
  if (role) h[brandIds.actAsHeader] = role
  return h
}
