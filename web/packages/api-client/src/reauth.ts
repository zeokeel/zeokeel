// 重新认证方式（第 9.2.4 节，ADR-089）：密码表单与 "通过 xx 重新验证" 入口。
import type { AuthSession } from './client.ts'

/** 可用于重新认证的外部身份源（GET /auth/session 的 reauth.idps）。 */
export interface ReauthIdp {
  id: string
  name: string
  kind: string
  /** 发起地址：/auth/oidc/{idp}/reauth 或 /auth/im/{idp}/reauth。 */
  url: string
}

export interface ReauthOptions {
  password: boolean
  idps: ReauthIdp[]
  /** 已注册通行密钥，可以用它重新验证（ADR-550）；旧后端没有该字段。 */
  webauthn?: boolean
}

export interface ReauthChoices {
  password: boolean
  idps: Array<ReauthIdp & { href: string }>
  webauthn?: boolean
}

/**
 * reauthChoices 由会话信息得出重新认证方式；returnTo 为完成后回到的站内地址（确认页）。
 * 后端未给出 reauth（旧版本）时只提供密码；发起地址只接受站内的 /auth/ 路径。
 */
export function reauthChoices(session: AuthSession | undefined, returnTo: string): ReauthChoices {
  const opts = session?.reauth
  if (!opts) return { password: true, idps: [] }
  return {
    password: opts.password,
    webauthn: opts.webauthn === true,
    idps: opts.idps
      .filter((i) => i.url.startsWith('/auth/'))
      .map((i) => ({ ...i, href: `${i.url}?returnTo=${encodeURIComponent(returnTo)}` })),
  }
}

/** 身份源重新验证失败回到确认页时（?reauth_error=）按原因选提示（ADR-550）。 */
export function reauthErrorKey(code: string | null): string {
  if (code === 'no_auth_time') return 'confirm.reauthNoAuthTime'
  if (code === 'idp_unavailable') return 'confirm.reauthUnavailable'
  return 'confirm.reauthFailed'
}
