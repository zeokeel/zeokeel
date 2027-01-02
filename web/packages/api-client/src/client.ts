import {
  ApiError,
  type ConfirmationGuide,
  ConfirmationNotExecutedError,
  type ConfirmationOutcome,
  ConfirmationRequiredError,
  errorFromResponse,
} from './errors.ts'
import type { ReauthOptions } from './reauth.ts'
import { currentSiteEnv, type SiteEnv, siteHeaders } from './site.ts'
import { defaultTransport, type Transport } from './transport.ts'
import type { CapabilityInfo } from './types.ts'
import { trimTrailingSlashes } from './url.ts'

/** 收到 428 时打开确认对话框（复用确认页组件，第 12.3.4 节），返回用户的决定与执行结果。 */
export type ConfirmationHandler = (guide: ConfirmationGuide, capability: string) => Promise<ConfirmationOutcome>

export interface ApiClientOptions {
  /** 站点根地址；默认同源相对路径。 */
  baseUrl?: string
  transport?: Transport
  confirm?: ConfirmationHandler
  /** 当前站点环境（决定 ZeoKeel-Env / ZeoKeel-Act-As，第 10.11 节）；默认按 location.pathname 的站点前缀判断。 */
  site?: () => SiteEnv
}

export interface CallOptions {
  signal?: AbortSignal
  /** mutation 与 job 的幂等键（第 10.7 节），作为 idempotency_key 参数发送。 */
  idempotencyKey?: string
  /** false 时 428 不打开确认对话框，直接抛出 ConfirmationRequiredError。 */
  confirm?: boolean
  /** false 时测试版中不带角色视角（ZeoKeel-Act-As），以本人身份调用。 */
  actAs?: boolean
  /**
   * 指定环境（覆盖按站点前缀的判断）：控制台（构建工作室）中以 'test' 调用测试版能力，例如邀请试用者
   * （测试版的 <app>.role.bind，第 6.20.6 节）；不带角色视角。
   */
  env?: SiteEnv['env']
  /**
   * 请求超时（毫秒）：到期中止请求并抛出可重试的 ApiError（code unavailable，"请求超时"）。
   * 网络中断时（如经代理的 HTTP/2 连接 PING 失败）请求可能一直挂起，界面据此显示错误与重试。缺省不限时。
   */
  timeoutMs?: number
}

export type MfaMethod = 'totp' | 'webauthn'

export type LoginResult = { status: 'ok' } | { status: 'mfa_required'; methods?: MfaMethod[] }

/** GET /auth/session 的输出（后端 internal/auth handleSession）。 */
export interface AuthSession {
  userId: string
  authTime: string
  authMethods: string[]
  reauthRequired: boolean
  totpEnabled: boolean
  recoveryCodesRemaining?: number
  /** 可用的重新认证方式（ADR-089）；旧后端没有该字段。 */
  reauth?: ReauthOptions
  /** 有本地密码、可在个人设置中修改密码（ADR-120）；旧后端没有该字段。 */
  localPassword?: boolean
}

/** POST /auth/totp/setup 的输出：enrollToken 10 分钟内提交给 /auth/totp/enable（第 9.2.1 节）。 */
export interface TotpSetup {
  secret: string
  otpauthUrl: string
  enrollToken: string
}

/** 恢复码只显示这一次。 */
export interface RecoveryCodes {
  recoveryCodes: string[]
}

export type WebAuthnCeremony = 'register' | 'login' | 'mfa' | 'reauth'

/** POST /auth/webauthn/{ceremony}/finish 的请求体（第 9.2.3 节）。 */
export interface WebAuthnFinishInput {
  credential: unknown
  name?: string
  returnTo?: string
}

export interface AuthApi {
  /** idp 为 LDAP 身份源 ID 时以目录账号登录（第 9.1 节）。 */
  login(input: { username: string; password: string; idp?: string }): Promise<LoginResult>
  /** TOTP 验证码 code 或恢复码 recoveryCode 二选一。 */
  mfa(input: { code: string } | { recoveryCode: string }): Promise<LoginResult>
  reauth(input: { password: string; code?: string }): Promise<LoginResult>
  logout(): Promise<void>
  session(): Promise<AuthSession>
  totpSetup(): Promise<TotpSetup>
  totpEnable(input: { enrollToken: string; code: string }): Promise<RecoveryCodes>
  totpDisable(): Promise<void>
  totpRecoveryCodes(): Promise<RecoveryCodes>
  /** 修改本人密码（POST /auth/password，ADR-120）：当前密码错误或新密码不符合策略时为 422。 */
  changePassword(input: { currentPassword: string; newPassword: string }): Promise<void>
  /** 返回 creation / request options（go-webauthn 的 {publicKey: …}，二进制为 base64url）。 */
  webauthnBegin(ceremony: WebAuthnCeremony): Promise<{ publicKey: Record<string, unknown> }>
  webauthnFinish(ceremony: WebAuthnCeremony, input: WebAuthnFinishInput): Promise<{ status: string; returnTo?: string }>
}

export interface ApiClient {
  /** 调用能力：POST /api/call/{capability}（第 10.11 节）。 */
  call<T = unknown>(capability: string, args?: Record<string, unknown>, opts?: CallOptions): Promise<T>
  /** 当前用户可用的能力：GET /api/capabilities[?app=]。 */
  capabilities(app?: string): Promise<CapabilityInfo[]>
  /** 上传附件内容：PUT <uploadUrl>，Authorization: Upload <token>（第 13.1.3 节第 2 步）。 */
  upload(uploadUrl: string, token: string, body: Blob, signal?: AbortSignal): Promise<void>
  /** 浏览器登录端点 /auth/*（第 9.2 节）。 */
  auth: AuthApi
}

// 能力 ID：小写、点分隔、至少两段（第 10.2 节）。
const CAPABILITY_ID = /^[a-z0-9_]+(\.[a-z0-9_]+)+$/

/** 把调用方的 signal 与超时合成一个 signal；timedOut 报告是否因超时中止。 */
function withTimeout(signal: AbortSignal | undefined, ms: number | undefined) {
  if (!ms || ms <= 0) return { signal, timedOut: () => false, clear: () => {} }
  const ac = new AbortController()
  let timedOut = false
  const onAbort = () => ac.abort(signal?.reason)
  if (signal?.aborted) ac.abort(signal.reason)
  else signal?.addEventListener('abort', onAbort, { once: true })
  const timer = setTimeout(() => {
    timedOut = true
    ac.abort(new DOMException('请求超时', 'AbortError'))
  }, ms)
  return {
    signal: ac.signal,
    timedOut: () => timedOut,
    clear: () => {
      clearTimeout(timer)
      signal?.removeEventListener('abort', onAbort)
    },
  }
}

export function createApiClient(opts: ApiClientOptions = {}): ApiClient {
  const base = trimTrailingSlashes(opts.baseUrl ?? '')
  const transport = opts.transport ?? defaultTransport
  const site = opts.site ?? currentSiteEnv

  /** scope：能力 ID 或应用 key；给出时按站点环境附加 ZeoKeel-Env / ZeoKeel-Act-As。 */
  async function send(
    path: string,
    method: 'GET' | 'POST',
    body?: unknown,
    signal?: AbortSignal,
    scope?: string,
    env?: SiteEnv['env'],
  ): Promise<Response> {
    const headers: Record<string, string> = {
      Accept: 'application/json',
      ...(env !== undefined ? siteHeaders({ env }, '') : scope === undefined ? {} : siteHeaders(site(), scope)),
    }
    const init: RequestInit = {
      method,
      headers,
      // BFF 会话 Cookie；跨源请求不携带凭据。非 GET 请求的 Origin 头由浏览器自动附加，后端据此做 CSRF 校验。
      credentials: 'same-origin',
      cache: 'no-store',
    }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json'
      init.body = JSON.stringify(body)
    }
    if (signal) init.signal = signal
    try {
      return await transport(base + path, init)
    } catch (e) {
      if (e instanceof DOMException && e.name === 'AbortError') throw e
      throw new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
    }
  }

  async function readJson(res: Response): Promise<unknown> {
    if (res.status === 204) return undefined
    const text = await res.text()
    if (text === '') return undefined
    try {
      return JSON.parse(text) as unknown
    } catch {
      if (res.ok) throw new ApiError(res.status, { code: 'internal', message: '响应不是有效的 JSON', retryable: false })
      return undefined
    }
  }

  async function handle(res: Response): Promise<unknown> {
    const json = await readJson(res)
    if (!res.ok) throw errorFromResponse(res.status, json, res.headers.get('X-Request-Id'))
    return json
  }

  const authPost = async (path: string, body: unknown): Promise<LoginResult> => {
    const json = (await handle(await send(path, 'POST', body))) as { status?: unknown; methods?: unknown } | undefined
    if (json?.status !== 'mfa_required') return { status: 'ok' }
    return Array.isArray(json.methods)
      ? { status: 'mfa_required', methods: json.methods as MfaMethod[] }
      : { status: 'mfa_required' }
  }
  const post = async <T>(path: string, body: unknown = {}): Promise<T> =>
    (await handle(await send(path, 'POST', body))) as T

  return {
    async call<T>(capability: string, args: Record<string, unknown> = {}, o: CallOptions = {}): Promise<T> {
      if (!CAPABILITY_ID.test(capability)) throw new TypeError(`非法的能力 ID：${capability}`)
      const body = o.idempotencyKey === undefined ? args : { ...args, idempotency_key: o.idempotencyKey }
      const limit = withTimeout(o.signal, o.timeoutMs)
      try {
        return (await handle(
          await send(`/api/call/${capability}`, 'POST', body, limit.signal, o.actAs === false ? '' : capability, o.env),
        )) as T
      } catch (e) {
        if (limit.timedOut())
          throw new ApiError(0, { code: 'unavailable', message: '请求超时，请检查网络后重试', retryable: true })
        if (e instanceof ConfirmationRequiredError && opts.confirm && o.confirm !== false) {
          const outcome = await opts.confirm(e.confirmation, capability)
          if (outcome.status === 'executed') return outcome.result as T
          throw new ConfirmationNotExecutedError(e.confirmation, outcome)
        }
        throw e
      } finally {
        limit.clear()
      }
    },

    async capabilities(app?: string): Promise<CapabilityInfo[]> {
      const params = new URLSearchParams()
      if (app) params.set('app', app)
      if (app && site().env === 'test') params.set('env', 'test')
      const q = params.size > 0 ? `?${params.toString()}` : ''
      const json = (await handle(await send(`/api/capabilities${q}`, 'GET', undefined, undefined, app ?? ''))) as {
        capabilities?: CapabilityInfo[]
      }
      return json?.capabilities ?? []
    },

    async upload(uploadUrl: string, token: string, body: Blob, signal?: AbortSignal): Promise<void> {
      const url = /^https?:\/\//i.test(uploadUrl) ? uploadUrl : base + uploadUrl
      const init: RequestInit = {
        method: 'PUT',
        headers: { Authorization: `Upload ${token}`, 'Content-Type': body.type || 'application/octet-stream' },
        body,
        credentials: 'same-origin',
        cache: 'no-store',
      }
      if (signal) init.signal = signal
      let res: Response
      try {
        res = await transport(url, init)
      } catch (e) {
        if (e instanceof DOMException && e.name === 'AbortError') throw e
        throw new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
      }
      await handle(res)
    },

    auth: {
      login: (input) => authPost('/auth/login', input),
      mfa: (input) => authPost('/auth/mfa', input),
      reauth: (input) => authPost('/auth/reauth', input),
      async logout() {
        await handle(await send('/auth/logout', 'POST', {}))
      },
      session: async () => (await handle(await send('/auth/session', 'GET'))) as AuthSession,
      totpSetup: () => post<TotpSetup>('/auth/totp/setup'),
      totpEnable: (input) => post<RecoveryCodes>('/auth/totp/enable', input),
      async totpDisable() {
        await post('/auth/totp/disable')
      },
      totpRecoveryCodes: () => post<RecoveryCodes>('/auth/totp/recovery-codes'),
      async changePassword(input) {
        await post('/auth/password', input)
      },
      webauthnBegin: (ceremony) => post(`/auth/webauthn/${ceremony}/begin`),
      webauthnFinish: (ceremony, input) => post(`/auth/webauthn/${ceremony}/finish`, input),
    },
  }
}
