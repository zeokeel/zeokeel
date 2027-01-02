// 登录页的身份提供方列表（GET /auth/idps，后端 internal/auth/idp.go）与 OIDC 登录入口（第 9.2.2 节）。
import { ApiError, errorFromResponse } from './errors.ts'
import { defaultTransport, type Transport } from './transport.ts'
import { trimTrailingSlashes } from './url.ts'

/**
 * GET /auth/idps 的一项：OIDC 与企业微信 / 钉钉 / 飞书（开启扫码时）带登录入口 loginUrl；
 * 企业微信 / 钉钉 / 飞书另有客户端内免登（inApp、inAppUrl）与客户端 User-Agent 标识 uaHint（ADR-083）。
 */
export interface LoginIdp {
  id: string
  name: string
  kind: string
  loginUrl?: string
  inApp?: boolean
  inAppUrl?: string
  uaHint?: string
}

export interface ListIdpsOptions {
  baseUrl?: string
  transport?: Transport
  signal?: AbortSignal
}

/** 登录页的登录方式：身份提供方列表与账号密码登录是否开启（ADR-423；旧服务端没有 password 字段时视为开启）。 */
export interface LoginOptions {
  items: LoginIdp[]
  password: boolean
}

/** listIdps 列出启用的身份提供方（未登录也可调用）。 */
export async function listIdps(o: ListIdpsOptions = {}): Promise<LoginIdp[]> {
  return (await listLoginOptions(o)).items
}

/** listLoginOptions 读取登录页的登录方式（GET /auth/idps）。 */
export async function listLoginOptions(o: ListIdpsOptions = {}): Promise<LoginOptions> {
  const base = trimTrailingSlashes(o.baseUrl ?? '')
  const init: RequestInit = {
    method: 'GET',
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
    cache: 'no-store',
  }
  if (o.signal) init.signal = o.signal
  let res: Response
  try {
    res = await (o.transport ?? defaultTransport)(`${base}/auth/idps`, init)
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
  }
  const text = await res.text()
  let json: unknown
  try {
    json = text ? JSON.parse(text) : undefined
  } catch {
    json = undefined
  }
  if (!res.ok) throw errorFromResponse(res.status, json)
  const body = json as { items?: unknown; password?: unknown } | undefined
  return {
    items: Array.isArray(body?.items) ? (body.items as LoginIdp[]) : [],
    password: body?.password !== false,
  }
}

/** oidcLoginHref：IdP 登录入口（站内路径）+ returnTo（登录后回到的站内路径）；不是站内入口时为 undefined。 */
export function oidcLoginHref(idp: LoginIdp, returnTo: string): string | undefined {
  const u = idp.loginUrl
  if (typeof u !== 'string' || !u.startsWith('/auth/oidc/') || u.includes('?')) return undefined
  return `${u}?returnTo=${encodeURIComponent(returnTo)}`
}

const SITE_LOGIN = /^\/auth\/(oidc|im)\/[^/?#]+\/login(\?mode=inapp)?$/

/** loginHref：OIDC 或企业微信 / 钉钉 / 飞书的登录入口（站内路径）+ returnTo；没有站内入口时为 undefined。 */
export function loginHref(idp: LoginIdp, returnTo: string): string | undefined {
  const u = idp.loginUrl
  if (typeof u !== 'string' || !SITE_LOGIN.test(u) || u.includes('?')) return undefined
  return `${u}?returnTo=${encodeURIComponent(returnTo)}`
}

/** inAppHref：IM 客户端内免登入口 + returnTo；未开启免登时为 undefined。 */
export function inAppHref(idp: LoginIdp, returnTo: string): string | undefined {
  const u = idp.inAppUrl
  if (!idp.inApp || typeof u !== 'string' || !u.startsWith('/auth/im/') || !SITE_LOGIN.test(u)) return undefined
  return `${u}&returnTo=${encodeURIComponent(returnTo)}`
}

/** sessionStorage 中记录已尝试自动免登的键（同一标签页只自动跳转一次，防止免登失败时循环）。 */
export const IM_AUTO_LOGIN_KEY = 'zeokeel.imAutoLogin'

type SessionStore = Pick<Storage, 'getItem' | 'setItem'>

/**
 * imAutoLoginHref：在企业微信 / 钉钉 / 飞书客户端内打开登录页时（User-Agent 含 uaHint），返回第一个开启免登的
 * 身份源的免登地址，并在 storage 中记下已尝试；登录页带错误、已尝试过、没有 storage 时返回 undefined。
 */
export function imAutoLoginHref(
  idps: LoginIdp[],
  userAgent: string,
  storage: SessionStore | undefined,
  returnTo: string,
  hasError: boolean,
): string | undefined {
  if (hasError || !storage) return undefined
  try {
    if (storage.getItem(IM_AUTO_LOGIN_KEY)) return undefined
  } catch {
    return undefined
  }
  const ua = userAgent.toLowerCase()
  for (const p of idps) {
    if (!p.uaHint || !ua.includes(p.uaHint.toLowerCase())) continue
    const href = inAppHref(p, returnTo)
    if (!href) continue
    try {
      storage.setItem(IM_AUTO_LOGIN_KEY, p.id)
    } catch {
      return undefined
    }
    return href
  }
  return undefined
}

/** 登录页账号密码表单的账号类型：value 为空串表示平台账号，否则为 LDAP 身份源 ID；label 为 null 时由界面显示 "平台账号"。 */
export interface LoginAccountOption {
  value: string
  label: string | null
}

/**
 * loginAccounts 由登录方式得出账号密码表单的账号类型（ADR-550）：有 LDAP 身份源时列出各目录与平台账号（账号密码登录
 * 关闭时不含平台账号），默认第一个目录；没有 LDAP 时 options 为空、不需要选择。showForm 为是否显示账号密码表单：
 * 有目录账号、账号密码登录开启、或没有任何其他入口时显示。
 * adminEntry 为账号密码登录已关闭、页面上另有入口时提供 "平台管理员登录"（ADR-551：关闭后平台管理员仍可用账号密码登录）；
 * admin 模式下只用平台账号（options 为空、idp 为空）并显示表单。
 */
export function loginAccounts(
  o: LoginOptions,
  mode: { admin?: boolean } = {},
): {
  options: LoginAccountOption[]
  defaultValue: string
  showForm: boolean
  adminEntry: boolean
} {
  const dirs = o.items.filter((i) => i.kind === 'ldap').map((i) => ({ value: i.id, label: i.name }))
  const others = o.items.filter((i) => i.kind !== 'ldap' && (i.loginUrl || i.inApp)).length
  const adminEntry = o.password === false && dirs.length + others > 0
  if (adminEntry && mode.admin) return { options: [], defaultValue: '', showForm: true, adminEntry }
  const showForm = dirs.length > 0 || o.password !== false || others === 0
  if (dirs.length === 0) return { options: [], defaultValue: '', showForm, adminEntry }
  const options: LoginAccountOption[] = o.password !== false ? [...dirs, { value: '', label: null }] : dirs
  return { options, defaultValue: dirs[0]?.value ?? '', showForm, adminEntry }
}
