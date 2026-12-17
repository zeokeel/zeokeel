import { describe, expect, it } from 'vitest'
import { ApiError } from './errors.ts'
import { listIdps, listLoginOptions, oidcLoginHref } from './idp.ts'
import type { Transport } from './transport.ts'

describe('listIdps', () => {
  it('GET /auth/idps，同源、不缓存；返回 items', async () => {
    const calls: Array<{ url: string; init: RequestInit }> = []
    const transport: Transport = async (url, init) => {
      calls.push({ url, init })
      return new Response(
        JSON.stringify({ items: [{ id: 'i1', name: '企业微信', kind: 'oidc', loginUrl: '/auth/oidc/i1/login' }] }),
        { status: 200 },
      )
    }
    const items = await listIdps({ transport, baseUrl: 'https://x.example/' })
    expect(items).toEqual([{ id: 'i1', name: '企业微信', kind: 'oidc', loginUrl: '/auth/oidc/i1/login' }])
    expect(calls[0]?.url).toBe('https://x.example/auth/idps')
    expect(calls[0]?.init.method).toBe('GET')
    expect(calls[0]?.init.credentials).toBe('same-origin')
  })
  it('错误响应抛出 ApiError；结构不对时为空列表', async () => {
    await expect(
      listIdps({ transport: async () => new Response('{"code":"unavailable","message":"x"}', { status: 503 }) }),
    ).rejects.toBeInstanceOf(ApiError)
    expect(await listIdps({ transport: async () => new Response('{}', { status: 200 }) })).toEqual([])
  })
})

describe('listLoginOptions（账号密码登录开关，ADR-423）', () => {
  it('password 为 false 时登录页不显示账号密码；没有该字段时视为开启', async () => {
    const r = (body: unknown) => async () => new Response(JSON.stringify(body), { status: 200 })
    expect(await listLoginOptions({ transport: r({ items: [], password: false }) })).toEqual({
      items: [],
      password: false,
    })
    expect(await listLoginOptions({ transport: r({ items: [] }) })).toEqual({ items: [], password: true })
  })
})

describe('oidcLoginHref', () => {
  it('只对带 loginUrl 的站内入口生成地址，附带 returnTo', () => {
    expect(
      oidcLoginHref({ id: 'i1', name: 'a', kind: 'oidc', loginUrl: '/auth/oidc/i1/login' }, '/m/apps/crm?x=1'),
    ).toBe('/auth/oidc/i1/login?returnTo=%2Fm%2Fapps%2Fcrm%3Fx%3D1')
    expect(oidcLoginHref({ id: 'i2', name: 'b', kind: 'ldap' }, '/')).toBeUndefined()
    expect(oidcLoginHref({ id: 'i3', name: 'c', kind: 'oidc', loginUrl: 'https://evil/x' }, '/')).toBeUndefined()
    expect(oidcLoginHref({ id: 'i3', name: 'c', kind: 'oidc', loginUrl: '//evil/x' }, '/')).toBeUndefined()
  })
})
