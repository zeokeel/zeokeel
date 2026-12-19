// 开放 API 鉴权（ADR-080）：个人设置 → API 令牌（新建、只显示一次、调用示例、吊销），
// 平台管理 → OAuth 客户端 → 服务账号的 API 密钥（第 9.9 节）。
import type { Args } from '../../mock/backend.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const day = 86_400_000

function tokenStore() {
  const items: Array<Record<string, unknown>> = []
  const create = (a: Args, userId: string, kind: 'personal' | 'service') => {
    const id = `tok-${items.length + 1}`
    const token = `${kind === 'personal' ? 'zkp_' : 'zks_'}MOCK${items.length + 1}_secretpart`
    const row = {
      id,
      kind,
      userId,
      ...(a.clientId ? { clientId: a.clientId } : {}),
      name: a.name,
      displayPrefix: token.slice(0, 12),
      scopes: a.scopes,
      expiresAt: new Date(Date.now() + Number(a.expiresInDays) * day).toISOString(),
      createdAt: new Date().toISOString(),
      status: 'active',
    }
    items.push(row)
    return { ...row, token }
  }
  return { items, create }
}

test('我的 API 令牌：新建令牌只显示一次、列表不含令牌、吊销 @mock', async ({ page, backend, crm, loginAs }) => {
  crm.installApp()
  const store = tokenStore()
  backend.on('platform.token.list', (_a: Args, ctx) => ({ items: store.items.filter((t) => t.userId === ctx.user.id) }))
  backend.on('platform.token.create', (a: Args, ctx) => store.create(a, ctx.user.id, 'personal'))
  backend.on('platform.token.revoke', (a: Args) => {
    const t = store.items.find((x) => x.id === a.id)
    if (t) t.status = 'revoked'
    return {}
  })
  await loginAs('sales1')
  await page.goto('/me')
  await page.getByRole('link', { name: 'API 令牌' }).first().click()
  await expect(page).toHaveURL(/\/me\/api-tokens$/)
  await expect(page.getByText('还没有 API 令牌')).toBeVisible()

  await page.getByRole('button', { name: '新建令牌' }).click()
  const dlg = page.getByRole('dialog')
  await dlg.getByLabel('名称').fill('每晚同步报表')
  // 没有选择访问范围时不能创建
  await dlg.getByRole('button', { name: /^创\s*建$/ }).click()
  await expect(page.getByText('请至少选择一项访问范围')).toBeVisible()
  expect(backend.callsOf('platform.token.create')).toHaveLength(0)

  await dlg.getByLabel('客户关系管理 的访问级别').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '只读' }).click()
  // 普通成员不能授予应用管理级别
  await dlg.getByLabel('客户关系管理 的访问级别').click()
  await expect(
    page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '管理' }),
  ).toHaveCount(0)
  await page.keyboard.press('Escape')
  await dlg.getByRole('button', { name: /^创\s*建$/ }).click()

  await expect.poll(() => backend.callsOf('platform.token.create').length).toBe(1)
  expect(backend.callsOf('platform.token.create')[0]?.args).toMatchObject({
    name: '每晚同步报表',
    expiresInDays: 90,
    scopes: ['app:crm:read'],
  })
  const created = page.locator('[data-zk="token-created"]')
  await expect(created).toContainText('只显示这一次')
  await expect(created.locator('[data-zk="token-value"]')).toContainText('zkp_MOCK1_secretpart')
  await expect(created).toContainText('Authorization: Bearer zkp_MOCK1_secretpart')
  await expect(created).toContainText('/api/capabilities?app=crm')
  await page.getByRole('button', { name: '我已保存' }).click()

  // 列表只显示前缀，不再显示完整令牌
  const row = page.getByRole('row').filter({ hasText: '每晚同步报表' })
  await expect(row).toContainText('zkp_MOCK1_se…')
  await expect(row).toContainText('客户关系管理 · 只读')
  await expect(row).toContainText('从未使用')
  await expect(page.getByText('zkp_MOCK1_secretpart')).toHaveCount(0)

  await (await rowMenuItem(page, row, '吊\\s*销')).click()
  await page
    .getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })
    .last()
    .click()
  await expect(page.getByText('令牌已吊销')).toBeVisible()
  await expect(row).toContainText('已吊销')
  await expect(row.locator('[data-action="row-more"]')).toHaveCount(0)
})

test('服务账号的 API 密钥：管理员创建与吊销 @mock', async ({ page, backend, crm, loginAs }) => {
  crm.installApp()
  const store = tokenStore()
  backend.on('platform.oauth.client.list', () => ({
    items: [
      {
        id: 'svc-erp',
        name: 'ERP 对接',
        kind: 'service',
        tokenEndpointAuthMethod: 'client_secret_basic',
        createdAt: '2026-12-01T00:00:00Z',
        status: 'active',
      },
    ],
  }))
  backend.on('platform.token.list', (a: Args) => ({ items: store.items.filter((t) => t.clientId === a.clientId) }))
  backend.on('platform.token.service.create', (a: Args) => store.create(a, 'svc-user', 'service'))
  backend.on('platform.token.revoke', (a: Args) => {
    const t = store.items.find((x) => x.id === a.id)
    if (t) t.status = 'revoked'
    return {}
  })
  await loginAs('admin')
  await page.goto('/admin/oauth-clients')
  await page.getByRole('row').filter({ hasText: 'ERP 对接' }).getByRole('button', { name: 'API 密钥' }).click()
  const drawer = page.locator('[data-zk="service-keys"]')
  await expect(page.getByText('ERP 对接 的 API 密钥')).toBeVisible()
  await expect(drawer).toContainText('服务账号不能完成人工确认')
  await drawer.getByLabel('名称').fill('生产环境')
  await drawer.getByLabel('客户关系管理 的访问级别').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '读写' }).click()
  await drawer.getByRole('button', { name: '创建密钥' }).click()
  await expect.poll(() => backend.callsOf('platform.token.service.create').length).toBe(1)
  expect(backend.callsOf('platform.token.service.create')[0]?.args).toMatchObject({
    clientId: 'svc-erp',
    name: '生产环境',
    expiresInDays: 365,
    scopes: ['app:crm:write'],
  })
  await expect(drawer.locator('[data-zk="token-value"]')).toContainText('zks_MOCK1_secretpart')
  await drawer.getByRole('button', { name: '我已保存' }).click()
  await expect(drawer.locator('[data-zk="token-value"]')).toHaveCount(0)
  const row = drawer.getByRole('row').filter({ hasText: '生产环境' })
  await expect(row).toContainText('客户关系管理 · 读写')
  await (await rowMenuItem(page, row, '吊\\s*销')).click()
  await page
    .getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })
    .last()
    .click()
  await expect(row).toContainText('已吊销')
  expect(backend.callsOf('platform.token.revoke')[0]?.args).toMatchObject({ id: 'tok-1' })
})

test('OAuth 客户端：创建结果对话框关闭后密钥不留在页面中 @mock', async ({ page, backend, crm, loginAs }) => {
  crm.installApp()
  backend.on('platform.oauth.client.list', () => ({ items: [] }))
  backend.on('platform.oauth.client.create', () => ({
    id: 'svc-new',
    clientSecret: 'cs_MOCK_secret_value',
    serviceUserId: 'svc-user-1',
  }))
  await loginAs('admin')
  await page.goto('/admin/oauth-clients')
  await page.getByRole('button', { name: '新建客户端' }).first().click()
  const dialog = page.getByRole('dialog').filter({ has: page.getByLabel('名称') })
  await dialog.getByLabel('名称').fill('ERP')
  await dialog.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect(page.getByText('cs_MOCK_secret_value')).toBeVisible()
  await page
    .getByRole('dialog')
    .filter({ hasText: 'cs_MOCK_secret_value' })
    .getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })
    .click()
  // 隐藏的 DOM（含输入框的 value）中也不能留有密钥
  await expect.poll(() => page.content()).not.toContain('cs_MOCK_secret_value')
})
