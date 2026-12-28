import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { LoginPage } from './LoginPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

async function render(options?: unknown, path = '/login'): Promise<string> {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  if (options) qc.setQueryData(['auth.login-options'], options)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <LoginPage />
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

describe('登录页表单（可访问性）', () => {
  it('卡片以标题命名；用户名、密码有关联的 label，自动填充提示齐全', async () => {
    const html = await render()
    expect(html).toMatch(/<section[^>]*class="[^"]*zk-auth-card"[^>]*aria-labelledby="zk-login-title"/)
    expect(html).toMatch(/<h1[^>]*id="zk-login-title"[^>]*>欢迎回来<\/h1>/)
    expect(html).toMatch(/<label[^>]*for="username"[^>]*>用户名<\/label>/)
    expect(html).toMatch(/<label[^>]*for="password"[^>]*>密码<\/label>/)
    expect(html).toMatch(/<input(?=[^>]*id="username")(?=[^>]*autocomplete="username")/i)
    expect(html).toMatch(/<input(?=[^>]*id="password")(?=[^>]*autocomplete="current-password")/i)
  })

  it('登录按钮是表单的提交按钮（回车即可提交），并带悬停扫光层', async () => {
    const html = await render()
    expect(html).toMatch(/<button[^>]*type="submit"[^>]*class="[^"]*zk-auth-submit/)
  })

  it('标题、说明与表单依次进场（序号递增）', async () => {
    const html = await render()
    const card = html.slice(html.indexOf('zk-auth-card"'))
    const seq = [...card.matchAll(/--zk-auth-i:(\d+)/g)].map((m) => Number(m[1]))
    expect(seq.length).toBeGreaterThanOrEqual(3)
    expect([...seq].sort((a, b) => a - b)).toEqual(seq)
  })
})

describe('LDAP 目录账号登录（ADR-550）', () => {
  it('有 LDAP 身份源时显示账号类型，默认目录账号', async () => {
    const html = await render({
      items: [
        { id: 'l1', name: '公司 LDAP', kind: 'ldap' },
        { id: 'o1', name: '公司统一登录', kind: 'oidc', loginUrl: '/auth/oidc/o1/login' },
      ],
      password: true,
    })
    expect(html).toContain('data-zk="login-account"')
    expect(html).toContain('公司 LDAP')
    expect(html).toContain('平台账号')
  })
  it('账号密码登录关闭、只有 LDAP 与单点登录时仍显示目录账号表单', async () => {
    const html = await render({
      items: [
        { id: 'l1', name: '公司 LDAP', kind: 'ldap' },
        { id: 'o1', name: '公司统一登录', kind: 'oidc', loginUrl: '/auth/oidc/o1/login' },
      ],
      password: false,
    })
    expect(html).toMatch(/<label[^>]*for="password"[^>]*>密码<\/label>/)
    expect(html).not.toContain('平台账号')
  })
  it('没有 LDAP 时不显示账号类型', async () => {
    const html = await render({ items: [], password: true })
    expect(html).not.toContain('data-zk="login-account"')
  })
})

describe('平台管理员登录（ADR-551）', () => {
  const oidcOnly = {
    items: [{ id: 'o1', name: '公司统一登录', kind: 'oidc', loginUrl: '/auth/oidc/o1/login' }],
    password: false,
  }
  it('账号密码登录关闭时不显示表单，但提供平台管理员登录入口', async () => {
    const html = await render(oidcOnly)
    expect(html).not.toMatch(/<label[^>]*for="password"/)
    expect(html).toContain('data-zk="login-admin"')
    expect(html).toContain('平台管理员登录')
  })
  it('?admin=1 显示平台账号表单与说明，可返回', async () => {
    const html = await render(oidcOnly, '/login?admin=1')
    expect(html).toMatch(/<label[^>]*for="password"[^>]*>密码<\/label>/)
    expect(html).toContain('data-zk="login-admin-hint"')
    expect(html).toContain('data-zk="login-admin-back"')
    expect(html).not.toContain('data-zk="login-account"')
  })
  it('账号密码登录开启时没有管理员入口', async () => {
    const html = await render({ ...oidcOnly, password: true })
    expect(html).not.toContain('data-zk="login-admin"')
  })
})
