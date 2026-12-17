// 我的 API 令牌（个人访问令牌）与服务账号密钥的表单逻辑（platform.token.*，ADR-080）。
import { type ApiTokenCreateInput, type ApiTokenStatus, buildTokenScopes, type TokenLevel } from '@zeokeel/api-client'

export interface TokenForm {
  name?: string | undefined
  expiresInDays?: number | undefined
  platform: TokenLevel
  apps: Record<string, TokenLevel>
}

/** 有效期选项（天）。 */
export const EXPIRY_DAYS = [7, 30, 90, 180, 365, 730] as const

/** 不超过上限的有效期选项（个人令牌 365 天，服务账号密钥 730 天）。 */
export function expiryOptions(maxDays: number): number[] {
  return EXPIRY_DAYS.filter((d) => d <= maxDays)
}

/** 表单 → platform.token.create；clientId 非空时为 platform.token.service.create。 */
export function tokenFormInput(f: TokenForm, clientId?: string): ApiTokenCreateInput {
  return {
    ...(clientId ? { clientId } : {}),
    name: (f.name ?? '').trim(),
    expiresInDays: f.expiresInDays ?? 90,
    scopes: buildTokenScopes({ platform: f.platform, apps: f.apps }),
  }
}

/** 表单的问题：没有选择任何访问范围（noScope）。 */
export function tokenFormProblem(f: TokenForm): 'noScope' | undefined {
  return buildTokenScopes({ platform: f.platform, apps: f.apps }).length === 0 ? 'noScope' : undefined
}

const RANK: Record<ApiTokenStatus, number> = { active: 0, expired: 1, revoked: 2 }

/** 有效的在前，其次已过期、已吊销；同组按创建时间新的在前。 */
export function sortTokens<T extends { status: ApiTokenStatus; createdAt: string }>(items: readonly T[]): T[] {
  return [...items].sort(
    (a, b) => RANK[a.status] - RANK[b.status] || new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime(),
  )
}
