// 微信 ClawBot（第 21.12.5 节，ADR-303～306）：员工把个人助理绑定到自己的微信，在微信里对话与接收提醒。
// - platform.assistant.wechat.get / bind / update / unbind：仅界面、仅本人；
// - platform.assistant.wechat.admin.get / admin.set：仅界面、仅平台管理员。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string; signal?: AbortSignal }

export const WECHAT_KEY = ['assistant', 'wechat'] as const
export const WECHAT_ADMIN_KEY = ['admin', 'wechat'] as const

export type WechatProblem = 'qr_expired' | 'bound_elsewhere' | 'session_expired' | 'need_message' | 'connection'

export interface WechatBinding {
  status: 'pending' | 'active' | 'expired' | 'none'
  notify: boolean
  /** 扫码中：要渲染成二维码的内容。 */
  qrUrl?: string
  qrState?: 'wait' | 'scaned' | 'need_verify' | string
  qrExpiresAt?: string
  boundAt?: string
  lastInboundAt?: string
  lastOutboundAt?: string
  problem?: WechatProblem
}

export interface WechatView {
  /** 管理员已开启且平台可用。 */
  available: boolean
  binding?: WechatBinding
}

export interface WechatAdminView {
  enabled: boolean
  baseUrl: string
  defaultBaseUrl: string
  available?: boolean
  counts: { active: number; pending: number; problem: number }
}

export type WechatPhase = 'unavailable' | 'unbound' | 'scanning' | 'scanned' | 'bound' | 'expired'

/** 绑定面板该显示哪一步。 */
export function wechatPhase(v: WechatView): WechatPhase {
  if (!v.available) return 'unavailable'
  const b = v.binding
  if (!b || b.status === 'none') return 'unbound'
  if (b.status === 'pending') return b.qrState === 'scaned' || b.qrState === 'need_verify' ? 'scanned' : 'scanning'
  if (b.status === 'expired') return 'expired'
  return 'bound'
}

/** 侧栏与手机版 "我的" 里的一句话状态（ADR-351）：未开启 / 未绑定 / 绑定中 / 已绑定 / 需重新绑定。 */
export type WechatStatus = 'off' | 'unbound' | 'binding' | 'bound' | 'expired'

export function wechatStatus(v: WechatView): WechatStatus {
  const p = wechatPhase(v)
  if (p === 'unavailable') return 'off'
  if (p === 'scanning' || p === 'scanned') return 'binding'
  return p
}

function sig(opts: { signal?: AbortSignal }) {
  return opts.signal ? { signal: opts.signal } : {}
}

export async function getWechat(client: Caller, opts: { signal?: AbortSignal } = {}): Promise<WechatView> {
  return client.call<WechatView>('platform.assistant.wechat.get', {}, sig(opts))
}

export async function bindWechat(client: Caller, opts: MutOpts = {}): Promise<WechatView> {
  return client.call<WechatView>('platform.assistant.wechat.bind', {}, opts)
}

export async function updateWechat(
  client: Caller,
  input: { notify: boolean },
  opts: MutOpts = {},
): Promise<WechatView> {
  return client.call<WechatView>('platform.assistant.wechat.update', { ...input }, opts)
}

export async function unbindWechat(client: Caller, opts: MutOpts = {}): Promise<WechatView> {
  return client.call<WechatView>('platform.assistant.wechat.unbind', {}, opts)
}

export async function getWechatAdmin(client: Caller, opts: { signal?: AbortSignal } = {}): Promise<WechatAdminView> {
  return client.call<WechatAdminView>('platform.assistant.wechat.admin.get', {}, sig(opts))
}

export async function setWechatAdmin(
  client: Caller,
  input: { enabled?: boolean; baseUrl?: string },
  opts: MutOpts = {},
): Promise<WechatAdminView> {
  return client.call<WechatAdminView>('platform.assistant.wechat.admin.set', { ...input }, opts)
}
