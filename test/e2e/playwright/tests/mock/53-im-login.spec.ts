// 企业微信 / 钉钉 / 飞书：登录页扫码按钮、客户端内自动免登（同一标签页只自动一次）、登录失败提示，
// 以及平台管理中的身份源结构化表单（规格第 9.1.2、9.2.5、12.6 节，ADR-083、084、085）。
import type { Page } from '@playwright/test'
import type { Args } from '../../mock/backend.ts'
import { installConnectors } from '../../mock/connectors.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const idps = [
  {
    id: 'w1',
    name: '企业微信',
    kind: 'wecom',
    loginUrl: '/auth/im/w1/login',
    inApp: true,
    inAppUrl: '/auth/im/w1/login?mode=inapp',
    uaHint: 'wxwork',
  },
  { id: 'o1', name: '公司 SSO', kind: 'oidc', loginUrl: '/auth/oidc/o1/login' },
]

/** 模拟 GET /auth/idps 与 IM 登录入口（记录跳转到的地址）。 */
async function mockIdps(page: Page): Promise<string[]> {
  const visits: string[] = []
  await page.route(/\/auth\/idps$/, (r) => r.fulfill({ json: { items: idps } }))
  await page.route(/\/auth\/im\//, (r) => {
    visits.push(new URL(r.request().url()).pathname + new URL(r.request().url()).search)
    return r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>im</title><p>im</p>' })
  })
  return visits
}

test('电脑登录页：显示企业微信扫码登录与 SSO 入口，不自动跳转 @mock', async ({ page }) => {
  const visits = await mockIdps(page)
  await page.goto('/login?returnTo=%2Fapps')
  const scan = page.getByRole('link', { name: '企业微信扫码登录' })
  await expect(scan).toHaveAttribute('href', '/auth/im/w1/login?returnTo=%2Fapps')
  await expect(page.getByRole('link', { name: '公司 SSO' })).toHaveAttribute(
    'href',
    '/auth/oidc/o1/login?returnTo=%2Fapps',
  )
  await page.waitForTimeout(300)
  expect(visits).toEqual([])
})

test('登录失败回到登录页时用业务语言提示 @mock', async ({ page }) => {
  await mockIdps(page)
  await page.goto('/login?error=im_failed')
  await expect(page.getByText('没有登录成功，请重新扫码，或改用账号密码登录')).toBeVisible()
  await page.goto('/login?error=not_allowed')
  await expect(page.getByText('这个账号还不能登录本系统，请联系管理员开通')).toBeVisible()
})

test.describe('在企业微信客户端内打开', () => {
  test.use({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 wxwork/4.1.20' })

  test('自动免登；免登失败回到登录页时不再循环跳转 @mock', async ({ page }) => {
    const visits = await mockIdps(page)
    await page.goto('/m/login?next=%2Fapps')
    await expect.poll(() => visits.length).toBe(1)
    expect(visits[0]).toBe('/auth/im/w1/login?mode=inapp&returnTo=%2Fm%2Fapps')
    // 等免登跳转完成，再模拟回到登录页（否则两次导航相互打断）
    await page.waitForURL(/\/auth\/im\/w1\/login/)
    await expect(page.getByText('im', { exact: true })).toBeVisible()
    // 同一标签页再次回到登录页（例如免登失败）：只显示提示和登录方式，不再自动跳转
    await page.goto('/m/login?error=im_failed')
    await expect(page.getByText('没有登录成功，请重新扫码，或改用账号密码登录')).toBeVisible()
    await page.goto('/m/login')
    await expect(page.getByRole('button', { name: '企业微信登录' })).toBeVisible()
    await page.waitForTimeout(300)
    expect(visits).toHaveLength(1)
  })
})

test('平台管理：登录方式页展开企业微信，"更多设置" 打开完整设置，填写工作通知类别与组织同步（ADR-421） @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  installConnectors(backend)
  backend.on('platform.idp.update', (a: Args) => ({ id: 'idp-wecom', ...a }))
  await loginAs('admin')
  // 旧地址 /admin/idp 跳到登录方式
  await page.goto('/admin/idp')
  await expect(page).toHaveURL(/\/admin\/login-methods$/)
  const wecom = page.locator('[data-zk="login-method"][data-method="wecom"]')
  // 新建只有单点登录与 LDAP；企业微信在上方自己一行，不在 "单点登录与 LDAP" 里重复
  await expect(page.locator('[data-zk="login-methods"]')).toContainText('还没有单点登录或 LDAP')
  await wecom.locator('[data-action="login-method-expand"]').click()
  await wecom.locator('[data-action="enterprise-app-more"]').click()
  const dialog = page.getByRole('dialog')
  // 凭据引用登录方式那一行的应用凭据；回调地址按身份源显示，并提示可信域名
  await expect(dialog.locator('[data-zk="im-idp-app-ref"]')).toContainText('ww-demo-corp')
  await expect(dialog.locator('[data-zk="im-callback"]')).toContainText('/auth/im/idp-wecom/callback')
  await expect(dialog.getByText(/可信域名/).first()).toBeVisible()
  await expect(dialog.locator('textarea')).toBeHidden()
  await dialog.getByLabel('同步部门与人员').click()
  await dialog.getByText('自动把他的内容交接给直属上级').click()
  await dialog.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect.poll(() => backend.callsOf('platform.idp.update').length).toBe(1)
  const args = backend.callsOf('platform.idp.update')[0]?.args ?? {}
  expect(args).toMatchObject({ id: 'idp-wecom' })
  expect(args.config).toMatchObject({ clientId: 'ww-demo-corp', agentId: '1000002' })
  expect(args.sync).toMatchObject({ provider: 'wecom', enabled: true, handoverTo: 'manager' })
  // 应用凭据只在登录方式那一行里改，这里不提交密钥
  expect(args).not.toHaveProperty('secret')
})

test('平台管理：编辑已有企业微信身份源时显示回调地址 @mock', async ({ page, backend, loginAs }) => {
  const idp = {
    id: 'w1',
    name: '企业微信',
    kind: 'wecom',
    enabled: true,
    config: { clientId: 'ww-fake', agentId: '1000002', qrLogin: true, inAppLogin: true },
    hasSecret: true,
    sync: null,
    linkedUsers: 3,
  }
  backend.on('platform.idp.list', () => ({ items: [idp] }))
  backend.on('platform.idp.update', (a: Args) => ({ ...idp, ...a }))
  await loginAs('admin')
  await page.goto('/admin/idp')
  await page.getByRole('row').filter({ hasText: '企业微信' }).getByRole('button', { name: '编辑' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.locator('[data-zk="im-callback"]')).toContainText('/auth/im/w1/callback')
  await dialog.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect.poll(() => backend.callsOf('platform.idp.update').length).toBe(1)
  // 密钥留空表示不修改
  expect(backend.callsOf('platform.idp.update')[0]?.args).not.toHaveProperty('secret')
})
