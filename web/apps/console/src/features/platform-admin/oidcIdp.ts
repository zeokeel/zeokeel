// OIDC 身份源的结构化表单（ADR-550）：表单字段在 Form 的 oidc.* 下；保存时保留原配置中表单没有的项。
// 配置键见规格第 9.1.1 节（platform.idp.config，kind = oidc）。

type Obj = Record<string, unknown>
const str = (v: unknown) => (typeof v === 'string' ? v : '')
const obj = (v: unknown): Obj => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Obj) : {})

export const DEFAULT_OIDC_SCOPES = 'openid profile email'

export interface OidcForm {
  issuer: string
  clientId: string
  /** 空格分隔。 */
  scopes: string
  tokenAuthMethod: 'client_secret_basic' | 'client_secret_post'
  useUserInfo: boolean
  linkEmail: boolean
  linkUsername: boolean
  existingUsersOnly: boolean
  subjectClaim: string
  usernameClaim: string
  emailClaim: string
  emailVerifiedClaim: string
  nameClaim: string
  caCert: string
  /** IdP 不提供发现文档时手工填写端点。 */
  manualEndpoints: boolean
  authorizationEndpoint: string
  tokenEndpoint: string
  jwksUri: string
  userinfoEndpoint: string
}

/** 身份源 config → OIDC 表单。 */
export function oidcForm(config: Obj): OidcForm {
  const c = obj(config.claims)
  const e = obj(config.endpoints)
  const scopes = Array.isArray(config.scopes) ? config.scopes.filter((s) => typeof s === 'string').join(' ') : ''
  return {
    issuer: str(config.issuer),
    clientId: str(config.clientId),
    scopes: scopes || DEFAULT_OIDC_SCOPES,
    tokenAuthMethod: config.tokenAuthMethod === 'client_secret_post' ? 'client_secret_post' : 'client_secret_basic',
    useUserInfo: config.useUserInfo === true,
    linkEmail: config.linkEmail === true,
    linkUsername: config.linkUsername === true,
    existingUsersOnly: config.existingUsersOnly === true,
    subjectClaim: str(c.subject),
    usernameClaim: str(c.username),
    emailClaim: str(c.email),
    emailVerifiedClaim: str(c.emailVerified),
    nameClaim: str(c.name),
    caCert: str(config.caCert),
    manualEndpoints: Object.keys(e).length > 0,
    authorizationEndpoint: str(e.authorizationEndpoint),
    tokenEndpoint: str(e.tokenEndpoint),
    jwksUri: str(e.jwksUri),
    userinfoEndpoint: str(e.userinfoEndpoint),
  }
}

/** 写入或删除（空值 / false）一个键。 */
function put(o: Obj, k: string, v: unknown) {
  if (v === undefined || v === null || v === false || (typeof v === 'string' && v.trim() === '')) delete o[k]
  else o[k] = typeof v === 'string' ? v.trim() : v
}

/** OIDC 表单 → platform.idp.create / update 的 config；保留原配置中表单没有的项。 */
export function oidcInput(f: OidcForm, original: Obj = {}): Obj {
  const config: Obj = { ...original }
  put(config, 'issuer', f.issuer)
  put(config, 'clientId', f.clientId)
  const scopes = f.scopes.split(/[\s,]+/).filter(Boolean)
  // 原配置没写 scopes、表单仍是默认值时不补写（服务端缺省即为默认值），没改动的配置保存后保持原样
  const untouched = original.scopes === undefined && scopes.join(' ') === DEFAULT_OIDC_SCOPES
  put(config, 'scopes', scopes.length > 0 && !untouched ? scopes : undefined)
  put(config, 'tokenAuthMethod', f.tokenAuthMethod === 'client_secret_post' ? f.tokenAuthMethod : undefined)
  put(config, 'useUserInfo', f.useUserInfo)
  put(config, 'linkEmail', f.linkEmail)
  put(config, 'linkUsername', f.linkUsername)
  put(config, 'existingUsersOnly', f.existingUsersOnly)
  put(config, 'caCert', f.caCert) // PEM 保留中间换行，只去掉首尾空白
  const claims: Obj = { ...obj(original.claims) }
  put(claims, 'subject', f.subjectClaim)
  put(claims, 'username', f.usernameClaim)
  put(claims, 'email', f.emailClaim)
  put(claims, 'emailVerified', f.emailVerifiedClaim)
  put(claims, 'name', f.nameClaim)
  put(config, 'claims', Object.keys(claims).length > 0 ? claims : undefined)
  if (f.manualEndpoints) {
    const e: Obj = { ...obj(original.endpoints) }
    put(e, 'authorizationEndpoint', f.authorizationEndpoint)
    put(e, 'tokenEndpoint', f.tokenEndpoint)
    put(e, 'jwksUri', f.jwksUri)
    put(e, 'userinfoEndpoint', f.userinfoEndpoint)
    config.endpoints = e
  } else {
    delete config.endpoints
  }
  return config
}

/** 在 IdP 登记的回调地址（redirect_uri）；新建时（还没有 ID）为 undefined。 */
export function oidcCallbackUrl(origin: string, id: string | undefined): string | undefined {
  return id ? `${origin.replace(/\/+$/, '')}/auth/oidc/${id}/callback` : undefined
}
