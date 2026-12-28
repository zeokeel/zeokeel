import { describe, expect, it } from 'vitest'
import type { AuthSession } from './client.ts'
import { reauthChoices } from './reauth.ts'

const base: AuthSession = {
  userId: 'u1',
  authTime: '2026-12-12T00:00:00Z',
  authMethods: ['im'],
  reauthRequired: true,
  totpEnabled: false,
}

describe('重新认证方式（第 9.2.4 节，ADR-089）', () => {
  it('列出身份源入口，returnTo 编码为站内地址', () => {
    const c = reauthChoices(
      {
        ...base,
        reauth: {
          password: false,
          idps: [
            { id: 'i1', name: '企业微信', kind: 'wecom', url: '/auth/im/i1/reauth' },
            { id: 'i2', name: '公司 SSO', kind: 'oidc', url: '/auth/oidc/i2/reauth' },
          ],
        },
      },
      '/confirm/c 1?x=1',
    )
    expect(c.password).toBe(false)
    expect(c.idps.map((i) => i.href)).toEqual([
      '/auth/im/i1/reauth?returnTo=%2Fconfirm%2Fc%201%3Fx%3D1',
      '/auth/oidc/i2/reauth?returnTo=%2Fconfirm%2Fc%201%3Fx%3D1',
    ])
    expect(c.idps[0]?.name).toBe('企业微信')
  })

  it('已注册通行密钥：提供通行密钥验证（ADR-550）', () => {
    const c = reauthChoices({ ...base, reauth: { password: false, idps: [], webauthn: true } }, '/confirm/c1')
    expect(c.webauthn).toBe(true)
    expect(reauthChoices({ ...base, reauth: { password: false, idps: [] } }, '/confirm/c1').webauthn).toBe(false)
  })

  it('旧后端没有 reauth 字段：只提供密码', () => {
    expect(reauthChoices(base, '/confirm/c1')).toEqual({ password: true, idps: [] })
    expect(reauthChoices(undefined, '/confirm/c1')).toEqual({ password: true, idps: [] })
  })

  it('只接受站内的发起地址', () => {
    const c = reauthChoices(
      {
        ...base,
        reauth: { password: true, idps: [{ id: 'x', name: 'x', kind: 'oidc', url: 'https://evil.example/x' }] },
      },
      '/confirm/c1',
    )
    expect(c.idps).toEqual([])
  })
})
