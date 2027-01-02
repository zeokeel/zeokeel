// 开放 API 的访问令牌（platform.token.*，后端 internal/platform/apitokens.go；规格第 9.9 节，ADR-080）。
import { trimTrailingSlashes } from './url.ts'

/** 令牌的访问级别：平台只有只读与读写（platform:admin 由平台管理员另行申请），应用另有管理。 */
export type TokenLevel = 'none' | 'read' | 'write' | 'admin'

export type ApiTokenStatus = 'active' | 'expired' | 'revoked'

/** platform.token.list 的一项（不含令牌本身）。 */
export interface ApiToken {
  id: string
  kind: 'personal' | 'service'
  userId: string
  clientId?: string
  name: string
  /** 令牌前 12 个字符，用于辨认。 */
  displayPrefix: string
  scopes: string[]
  expiresAt: string
  lastUsedAt?: string | null
  lastUsedIp?: string | null
  revokedAt?: string | null
  createdBy?: string
  createdAt: string
  status: ApiTokenStatus
}

export interface ApiTokenListInput {
  userId?: string
  clientId?: string
  includeRevoked?: boolean
}

export interface ApiTokenListOutput {
  items: ApiToken[]
}

/** platform.token.create（个人）与 platform.token.service.create（服务账号，另带 clientId）的输入。 */
export interface ApiTokenCreateInput {
  clientId?: string
  name: string
  scopes: string[]
  expiresInDays: number
}

/** 创建结果：token 只在这里出现一次。 */
export interface ApiTokenCreateOutput extends ApiToken {
  token: string
}

/** 令牌的访问范围选择：平台一项，应用按 key。 */
export interface TokenScopeSelection {
  platform: TokenLevel
  apps: Record<string, TokenLevel>
}

/** 由选择生成 scope 列表（"不访问" 省略）。 */
export function buildTokenScopes(sel: TokenScopeSelection): string[] {
  const out: string[] = []
  if (sel.platform !== 'none') out.push(`platform:${sel.platform}`)
  for (const [app, level] of Object.entries(sel.apps)) {
    if (level !== 'none') out.push(`app:${app}:${level}`)
  }
  return out
}

export type ParsedScope =
  | { target: 'platform'; level: Exclude<TokenLevel, 'none'> }
  | { target: 'app'; app: string; level: Exclude<TokenLevel, 'none'> }

const LEVELS = new Set(['read', 'write', 'admin'])

/** 解析一个 scope；不是平台或应用访问 scope 时返回 undefined。 */
export function parseTokenScope(scope: string): ParsedScope | undefined {
  const parts = scope.split(':')
  const level = parts[parts.length - 1] ?? ''
  if (!LEVELS.has(level)) return undefined
  const lv = level as Exclude<TokenLevel, 'none'>
  if (parts.length === 2 && parts[0] === 'platform') return { target: 'platform', level: lv }
  if (parts.length === 3 && parts[0] === 'app' && parts[1]) return { target: 'app', app: parts[1], level: lv }
  return undefined
}

/** scope 列表还原为选择（同一目标取最后一个）。 */
export function scopeSelection(scopes: readonly string[]): TokenScopeSelection {
  const sel: TokenScopeSelection = { platform: 'none', apps: {} }
  for (const s of scopes) {
    const p = parseTokenScope(s)
    if (p?.target === 'platform') sel.platform = p.level
    else if (p?.target === 'app') sel.apps[p.app] = p.level
  }
  return sel
}

/** 调用示例：以 Bearer 令牌调用一个能力（/api/call，规格第 10.11 节）。 */
export function apiTokenCurl(siteURL: string, token: string, capability: string, args = '{}'): string {
  const base = trimTrailingSlashes(siteURL)
  return [
    `curl -s ${base}/api/call/${capability} \\`,
    `  -H 'Authorization: Bearer ${token}' \\`,
    `  -H 'Content-Type: application/json' \\`,
    `  -d '${args}'`,
  ].join('\n')
}

/** 新令牌的调用示例：有平台访问时调用 "我的信息"；只有应用访问时列出第一个应用中该令牌可用的能力。 */
export function apiTokenExample(siteURL: string, token: string, scopes: readonly string[]): string {
  const parsed = scopes.map(parseTokenScope)
  if (parsed.some((p) => p?.target === 'platform')) return apiTokenCurl(siteURL, token, 'platform.user.me')
  const app = parsed.find((p) => p?.target === 'app')
  const base = trimTrailingSlashes(siteURL)
  const q = app?.target === 'app' ? `?app=${app.app}` : ''
  return [`curl -s '${base}/api/capabilities${q}' \\`, `  -H 'Authorization: Bearer ${token}'`].join('\n')
}
