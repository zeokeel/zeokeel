// 统一的应用页（ADR-486）：/apps 与 /admin/apps 是同一个页面、同一套操作，只是默认视图不同。
// 以前管理员在 /admin/apps 看表格（能启停删）、在 /apps 看卡片（只能打开 / 构建），两处切换很别扭。
import { expect, mockTest as test } from '../../support/fixtures.ts'

const access = { prod: true, test: true, admin: true }
const app = (key: string, name: string, status: string) => ({
  key,
  name,
  status,
  origin: 'blank',
  hasDraft: false,
  testEnvStatus: 'none',
  createdAt: '2026-11-01T00:00:00Z',
  updatedAt: '2026-11-02T00:00:00Z',
  launchedAt: status === 'active' ? '2026-11-02T00:00:00Z' : null,
  myAccess: access,
})

test('管理员：/apps 卡片带管理菜单，可切到列表；/admin/apps 是同一页面的列表视图 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  backend.on('platform.app.list', () => ({ items: [app('crm', '客户管理', 'active'), app('oa', '办公', 'disabled')] }))
  await loginAs('admin')
  await page.goto('/apps')
  const hub = page.locator('[data-page="my-apps"]')
  await expect(hub).toHaveAttribute('data-view', 'cards')
  await expect(hub.locator('[data-action="create-app"]')).toBeVisible()
  await expect(hub.locator('[data-action="import-app"]')).toBeVisible()
  // 卡片 "⋯" 里有停用
  const card = hub.locator('[data-zk="app-card"][aria-label="客户管理"]')
  await card.locator('[data-action="row-more"]').click()
  await expect(page.locator('[data-action="app-disable"]')).toBeVisible()
  await page.keyboard.press('Escape')
  await page.screenshot({ path: test.info().outputPath('apps-cards.png'), fullPage: true })
  // "已停用" 筛选
  await hub.locator('.ant-segmented-item-label[title="已停用"]').click()
  await expect(hub.locator('[data-zk="app-card"]')).toHaveCount(1)
  await hub.locator('.ant-segmented-item-label[title="全部"]').click()
  // 切到列表：URL 带 view=list，表格行可直接构建
  await hub.locator('[data-action="apps-view"]').getByTitle('列表').click()
  await expect(page).toHaveURL(/view=list/)
  await expect(hub).toHaveAttribute('data-view', 'list')
  await expect(hub.locator('[data-action="app-build"]').first()).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('apps-list.png'), fullPage: true })
  // 后台入口：同一页面，默认列表
  await page.goto('/admin/apps')
  await expect(page.locator('[data-page="my-apps"]')).toHaveAttribute('data-view', 'list')
})

test('普通员工：/apps 只有卡片，没有管理菜单、视图切换与导入 @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.app.list', () => ({ items: [app('crm', '客户管理', 'active')] }))
  await loginAs('sales1')
  await page.goto('/apps?view=list')
  const hub = page.locator('[data-page="my-apps"]')
  await expect(hub).toHaveAttribute('data-view', 'cards')
  await expect(hub.locator('[data-zk="app-card"]')).toHaveCount(1)
  await expect(hub.locator('[data-action="row-more"]')).toHaveCount(0)
  await expect(hub.locator('[data-action="apps-view"]')).toHaveCount(0)
  await expect(hub.locator('[data-action="import-app"]')).toHaveCount(0)
})

test('v3 默认主题：页标题 24/32、主按钮 8px、列表卡片 12px 无阴影、表头 13/500 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  backend.on('platform.app.list', () => ({
    items: [app('crm', '客户管理', 'active'), app('oa', '办公', 'disabled')],
  }))
  await loginAs('admin')
  await page.goto('/admin/apps')
  const h1 = page.locator('[data-zk="page-header"] h1').first()
  await expect(h1).toBeVisible()
  expect(await h1.evaluate((el) => {
    const cs = getComputedStyle(el)
    return { fontSize: cs.fontSize, lineHeight: cs.lineHeight }
  })).toEqual({ fontSize: '24px', lineHeight: '32px' })
  const create = page.locator('[data-action="create-app"]').first()
  await expect(create).toBeVisible()
  expect(await create.evaluate((el) => getComputedStyle(el).borderRadius)).toBe('8px')
  const card = page.locator('.ant-card').first()
  await expect(card).toBeVisible()
  expect(await card.evaluate((el) => {
    const cs = getComputedStyle(el)
    return { borderRadius: cs.borderRadius, boxShadow: cs.boxShadow }
  })).toEqual({ borderRadius: '12px', boxShadow: 'none' })
  const th = page.locator('.ant-table-thead th').first()
  await expect(th).toBeVisible()
  expect(await th.evaluate((el) => {
    const cs = getComputedStyle(el)
    return { fontSize: cs.fontSize, fontWeight: cs.fontWeight }
  })).toEqual({ fontSize: '13px', fontWeight: '500' })
})
