// 浏览器插件安装、连接（长期配对）与设备管理（platform.browser.pair.start / device.list / device.revoke，ADR-191、194）。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export interface BrowserDevice {
  id: string
  name: string
  browser: 'chrome' | 'edge' | (string & {})
  extVersion?: string
  online: boolean
  connectedAt?: string
  lastSeenAt?: string
  createdAt: string
}

export interface BrowserDeviceList {
  enabled: boolean
  available: boolean
  devices: BrowserDevice[]
  extension: { version?: string; downloadUrl?: string }
}

export interface BrowserPairing {
  code: string
  expiresAt: string
  bridgeUrl: string
}

export interface BrowserOverviewItem {
  deviceId: string
  userId: string
  userName: string
  name: string
  browser: string
  extVersion?: string
  online: boolean
  lastSeenAt?: string
  createdAt: string
}

export interface BrowserOverview {
  enabled: boolean
  available: boolean
  /** 不可用的原因（如站点地址不是 https，ADR-550）。 */
  reason?: string
  summary: { users: number; devices: number; online: number }
  items: BrowserOverviewItem[]
}

export const DEVICE_LIST_QUERY_KEY = ['platform.browser.device.list'] as const
export const BROWSER_OVERVIEW_QUERY_KEY = ['platform.browser.admin.overview'] as const
/** 正在连接时轮询设备列表的间隔；平时 10 秒刷新在线状态。 */
export const DEVICE_POLL_PAIRING_MS = 2000
export const DEVICE_POLL_MS = 10000

export function deviceListQuery(client: Caller) {
  return {
    queryKey: DEVICE_LIST_QUERY_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<BrowserDeviceList> =>
      client.call<BrowserDeviceList>('platform.browser.device.list', {}, { signal }),
  }
}

export function browserOverviewQuery(client: Caller) {
  return {
    queryKey: BROWSER_OVERVIEW_QUERY_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<BrowserOverview> =>
      client.call<BrowserOverview>('platform.browser.admin.overview', {}, { signal }),
  }
}

export async function startPairing(client: Caller, opts: { idempotencyKey?: string } = {}): Promise<BrowserPairing> {
  return client.call<BrowserPairing>('platform.browser.pair.start', {}, opts)
}

export async function revokeDevice(
  client: Caller,
  deviceId: string,
  opts: { idempotencyKey?: string } = {},
): Promise<{ revoked: boolean }> {
  return client.call<{ revoked: boolean }>('platform.browser.device.revoke', { deviceId }, opts)
}

/** 写入地址栏的配对片段：插件读到后提示员工确认（片段不发往服务器）。 */
export function pairHashFragment(code: string, bridgeUrl: string): string {
  return `#zk-pair=${encodeURIComponent(code)}&zk-bridge=${encodeURIComponent(bridgeUrl)}`
}

/** 去掉地址中的配对片段（连接成功/取消/过期后清除）。 */
export function stripPairHash(path: string): string {
  const i = path.indexOf('#zk-pair=')
  return i >= 0 ? path.slice(0, i) : path
}

export function pairRemainingSeconds(expiresAt: string, now: number): number {
  const t = Date.parse(expiresAt)
  if (Number.isNaN(t)) return 0
  return Math.max(0, Math.ceil((t - now) / 1000))
}

export function browserLabel(browser: string | undefined): string {
  return browser === 'edge' ? 'Edge' : 'Chrome'
}

/** 配对开始后新登记且在线的设备 = 本次连接成功。 */
export function deviceIsNew(d: BrowserDevice, since: number): boolean {
  const t = Date.parse(d.createdAt)
  return d.online && !Number.isNaN(t) && t >= since - 1000
}
