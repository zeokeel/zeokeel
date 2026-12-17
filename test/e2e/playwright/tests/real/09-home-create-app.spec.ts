// AI 首页与新建应用（真实后端；工作台已取消，ADR-440）。mock 套件没有发现这些问题，因为模拟后端的返回结构与真实后端不一致：
//   - 首页：/admin/apps 与首页共用 platform.app.list 查询缓存，形状不一致时客户端导航到首页报 "n.filter is not a function"；
//   - 新建应用：确认后 message 中的 <Link> 渲染在路由之外，整页白屏；
// 用例走界面入口（data-action="create-app"），覆盖空白应用与模板应用，并收集页面错误。
// 部署在各次运行（含 --repeat-each）间共用：结束时删除本次新建的应用。platform.app.list 按 key 排序、工作台只显示
// 前 6 个，残留的 blank* 应用会把 crm 挤出工作台（01 用例从工作台进入 crm）。

import type { Page } from '@playwright/test'
import { HomePage, LoginPage } from '../../pages/index.ts'
import { expect, Session, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

/** 收集未捕获异常与 React Router 错误页。 */
function watchErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (m) => {
    if (m.type() === 'error' && m.text().includes('React Router caught')) errors.push(m.text())
  })
  return errors
}

async function expectNoErrorPage(page: Page): Promise<void> {
  await expect(page.getByText('Unexpected Application Error')).toHaveCount(0)
  await expect(page.locator('body')).not.toHaveText(/^\s*$/)
}

/** 在 /admin/apps 经界面新建应用；提交后仍停留在应用列表（不白屏）。 */
/** 删除本次新建的应用（已上线，不能 discard；platform.app.delete 为 critical，新登录的会话在重新认证窗口内）。 */
async function deleteApps(baseURL: string, keys: string[]): Promise<void> {
  const admin = await Session.login(baseURL, adminUser, adminPass)
  try {
    for (const key of keys) {
      if ((await admin.call('platform.app.get', { key })).status !== 200) continue
      await admin.confirmAndCall('platform.app.delete', { key })
    }
  } finally {
    await admin.dispose()
  }
}

async function createViaUi(page: Page, key: string, name: string, template?: string): Promise<void> {
  await page.goto('/admin/apps')
  await page.locator('[data-action="create-app"]').click()
  const form = page.getByRole('dialog').filter({ has: page.getByLabel('应用标识') })
  await form.getByLabel('应用标识').fill(key)
  await form.getByLabel('名称', { exact: true }).fill(name)
  if (template) await form.getByLabel('模板').fill(template)
  await form.getByRole('button', { name: /确\s*定/ }).click()

  // v2：platform.app.create 为 medium、无需人工确认（ADR-023，第 10.13 节），提交后对话框关闭、列表出现新应用
  await expect(form).toBeHidden()
  await expect(page.getByRole('dialog', { name: '确认操作' })).toHaveCount(0)

  await expectNoErrorPage(page)
  await expect(page.locator('[data-action="create-app"]')).toBeVisible()
  await expect(page.getByRole('row').filter({ hasText: key })).toBeVisible()
}

test('首页 → 新建空白应用与模板应用 → 客户端导航回首页 → 进入应用 @real', async ({ page, baseURL }) => {
  const errors = watchErrors(page)
  await new LoginPage(page).goto()
  await new LoginPage(page).login(adminUser, adminPass)
  await expectNoErrorPage(page)
  // 工作台已取消（ADR-440）：登录后进入 AI 首页
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()

  const stamp = Date.now().toString(36).slice(-6)
  const blank = `blank${stamp}`
  const crm = `crm${stamp}`
  try {
    await createAndOpen(page, baseURL ?? '', stamp, blank, crm)
  } finally {
    await deleteApps(baseURL ?? '', [blank, crm])
  }
  expect(errors, errors.join('\n')).toEqual([])
})

async function createAndOpen(page: Page, baseURL: string, stamp: string, blank: string, crm: string): Promise<void> {
  await createViaUi(page, blank, `空白-${stamp}`)
  await createViaUi(page, crm, `CRM-${stamp}`, 'crm')

  const admin = await Session.login(baseURL, adminUser, adminPass)
  try {
    for (const key of [blank, crm]) {
      await expect
        .poll(async () => (await admin.call('platform.app.get', { key })).body.status, {
          message: `${key} 建库完成`,
          timeout: 120_000,
        })
        .toBe('active')
    }
  } finally {
    await admin.dispose()
  }

  // 从应用管理页客户端导航回 AI 首页（侧栏 "应用（N）" 与应用管理页共用 platform.app.list 查询缓存，曾报 n.filter is not a function）
  await page.goto('/admin/apps')
  await expect(page.getByRole('row').filter({ hasText: blank })).toBeVisible()
  await page.getByRole('link', { name: '返回 AI' }).click()
  await expect(page).toHaveURL(/\/assistant$/)
  await expectNoErrorPage(page)
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()
  // 全部应用在 /apps（第 12.11.2 节）：侧栏 "应用（N）" 弹层底部 "全部应用"，同样客户端导航进入
  await page.locator('[data-action="ai-rail-apps-open"]').click()
  await page.locator('[data-action="ai-launcher-classic"]').click()
  await expect(page).toHaveURL(/\/apps$/)
  await expect(new HomePage(page).myApps()).toBeVisible()
  const card = (name: string) => page.locator('[data-zk="app-card"]').filter({ hasText: name })
  await expect(card(`空白-${stamp}`)).toBeVisible()
  await expect(card(`CRM-${stamp}`)).toBeVisible()

  // 进入空白应用与模板应用的站点（/a/:app，第 12.2 节）
  await card(`空白-${stamp}`)
    .getByRole('link', { name: `打开 空白-${stamp}` })
    .click()
  await expect(page).toHaveURL(new RegExp(`/a/${blank}(/|$)`))
  await expectNoErrorPage(page)
  await page.goto('/apps')
  await card(`CRM-${stamp}`)
    .getByRole('link', { name: `打开 CRM-${stamp}` })
    .click()
  await expect(page).toHaveURL(new RegExp(`/a/${crm}/`))
  await expectNoErrorPage(page)
}
