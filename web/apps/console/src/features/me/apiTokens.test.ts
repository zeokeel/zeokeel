import { describe, expect, it } from 'vitest'
import { EXPIRY_DAYS, expiryOptions, sortTokens, tokenFormInput, tokenFormProblem } from './apiTokens.ts'

describe('API 令牌表单（ADR-080）', () => {
  const form = { name: ' 报表脚本 ', expiresInDays: 90, platform: 'read' as const, apps: { crm: 'write' as const } }

  it('表单 → platform.token.create：名称去空格，scope 由访问级别生成', () => {
    expect(tokenFormInput(form)).toEqual({
      name: '报表脚本',
      expiresInDays: 90,
      scopes: ['platform:read', 'app:crm:write'],
    })
    expect(tokenFormInput(form, 'svc-1')).toMatchObject({ clientId: 'svc-1' })
  })

  it('至少选择一项访问范围', () => {
    expect(tokenFormProblem({ ...form, platform: 'none', apps: { crm: 'none' } })).toBe('noScope')
    expect(tokenFormProblem(form)).toBeUndefined()
  })

  it('有效期选项不超过上限', () => {
    expect(EXPIRY_DAYS).toContain(365)
    expect(expiryOptions(30)).toEqual([7, 30])
    expect(expiryOptions(730).at(-1)).toBe(730)
  })

  it('列表：有效的在前，其次按创建时间新的在前', () => {
    const t = (id: string, status: 'active' | 'revoked' | 'expired', createdAt: string) => ({ id, status, createdAt })
    expect(
      sortTokens([t('a', 'revoked', '2026-12-03'), t('b', 'active', '2026-12-01'), t('c', 'active', '2026-12-02')]).map(
        (x) => x.id,
      ),
    ).toEqual(['c', 'b', 'a'])
  })
})
