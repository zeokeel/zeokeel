import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { LoginPage } from './LoginPage.tsx'

async function render(idps: unknown[], password = true, path = '/login') {
  const qc = new QueryClient()
  qc.setQueryData(['auth.login-options'], { items: idps, password })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient()}>
        <LoginPage />
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

describe('LoginPage', () => {
  it('本地登录表单 + OIDC IdP 入口（企业微信 / 钉钉 / 飞书免登走同一入口）', async () => {
    const html = await render([
      { id: 'i1', name: '企业微信', kind: 'oidc', loginUrl: '/auth/oidc/i1/login' },
      { id: 'i2', name: 'LDAP', kind: 'ldap' },
    ])
    expect(html).toContain('用户名')
    expect(html).toContain('其他登录方式')
    expect(html).toContain('data-idp="i1"')
    expect(html).toContain('企业微信')
    expect(html).not.toContain('data-idp="i2"')
  })
  it('标题为产品名，下方是主标语（ADR-047）', async () => {
    const html = await render([])
    expect(html).toContain('ZeoKeel')
    expect(html).toContain('按你的流程长出来的系统')
  })
  it('没有 IdP 时不显示其他登录方式', async () => {
    expect(await render([])).not.toContain('其他登录方式')
  })
  it('账号密码登录已关闭且有其他入口：不显示账号密码表单（ADR-423）', async () => {
    const html = await render([{ id: 'i1', name: '公司 SSO', kind: 'oidc', loginUrl: '/auth/oidc/i1/login' }], false)
    expect(html).not.toContain('用户名')
    expect(html).toContain('data-idp="i1"')
  })
  it('账号密码登录已关闭但没有其他入口：仍显示表单，避免页面空白', async () => {
    expect(await render([], false)).toContain('用户名')
  })
})

describe('LDAP 目录账号登录（ADR-550）', () => {
  it('有 LDAP 时显示账号类型；账号密码关闭时仍可用目录账号登录', async () => {
    const ldap = { id: 'l1', name: '公司 LDAP', kind: 'ldap' }
    const oidc = { id: 'o1', name: 'SSO', kind: 'oidc', loginUrl: '/auth/oidc/o1/login' }
    const on = await render([ldap, oidc])
    expect(on).toContain('data-zk="login-account"')
    expect(on).toContain('平台账号')
    const off = await render([ldap, oidc], false)
    expect(off).toContain('用户名')
    expect(off).toContain('使用 公司 LDAP 账号登录')
  })
})

describe('平台管理员登录（ADR-551）', () => {
  const oidc = [{ id: 'o1', name: '公司统一登录', kind: 'oidc', loginUrl: '/auth/oidc/o1/login' }]
  it('账号密码登录关闭时提供平台管理员登录入口', async () => {
    const html = await render(oidc, false)
    expect(html).not.toContain('id="password"')
    expect(html).toContain('data-zk="login-admin"')
  })
  it('?admin=1 显示平台账号表单与说明', async () => {
    const html = await render(oidc, false, '/login?admin=1')
    expect(html).toContain('id="password"')
    expect(html).toContain('data-zk="login-admin-hint"')
    expect(html).toContain('data-zk="login-admin-back"')
  })
  it('账号密码登录开启时没有管理员入口', async () => {
    expect(await render(oidc, true)).not.toContain('data-zk="login-admin"')
  })
})
