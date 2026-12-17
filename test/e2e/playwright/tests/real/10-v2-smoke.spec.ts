// 第 17.3 节 e2e 9（冒烟，真实后端）：以平台管理员、应用构建者、终端用户三种身份遍历控制台与应用站点的
// 固定路由（第 12.2 节），无未捕获异常、无控制台错误、无 CSP 违规（CSP 由公共 fixture 自动断言）；
// 工作台在 0 个应用（新的构建者、终端用户）与 ≥ 12 个应用（平台管理员）时都正常渲染。
// HTTP 层（SPA 回退、不缓存）与能力层断言在 Go 端到端 test/e2e/v2_e2e09_smoke_test.go 中。
//
// "控制台错误" 不含浏览器对非 2xx 网络响应打印的 "Failed to load resource"：页面按设计会收到 404 / 403
// （例如没有草稿时 draft.get 为 not_found），它们由界面处理，不是脚本错误。

import type { Page } from '@playwright/test'
import { LoginPage } from '../../pages/index.ts'
import { eventually, expect, Session, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''
const BUILDER_PASS = 'e2e-smoke-builder-password'
const USER_PASS = 'e2e-smoke-user-password'

function watchErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(`${page.url()}：${e.message}`))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource'))
      errors.push(`${page.url()}：${m.text()}`)
  })
  return errors
}

/** 打开每个路由，等待页面稳定后确认不是错误页、页面不空白。 */
async function visit(page: Page, routes: string[]): Promise<void> {
  for (const r of routes) {
    await page.goto(r)
    await page.waitForLoadState('networkidle')
    await expect(page.getByText('Unexpected Application Error'), r).toHaveCount(0)
    await expect(page.locator('body'), r).not.toHaveText(/^\s*$/)
  }
}

async function ensureUser(admin: Session, username: string, password: string): Promise<string> {
  const list = await admin.must('platform.user.list', { query: username })
  const found = (list.items as Array<{ id: string; username: string }>).find((u) => u.username === username)
  if (found) return found.id
  const u = await admin.confirmAndCall('platform.user.create', { username, displayName: username, password })
  return String(u.id)
}

async function waitActive(admin: Session, key: string): Promise<void> {
  await eventually(
    `应用 ${key} 变为 active`,
    120_000,
    async () => (await admin.call('platform.app.get', { key })).body.status === 'active',
  )
}

const consoleRoutes = (app: string) => [
  '/',
  '/new',
  '/new?mode=steps',
  '/templates',
  '/templates/expense',
  `/studio/${app}`,
  `/studio/${app}/build`,
  `/studio/${app}/model`,
  `/studio/${app}/flows`,
  `/studio/${app}/pages`,
  `/studio/${app}/roles`,
  `/studio/${app}/test`,
  `/studio/${app}/publish`,
  `/studio/${app}/versions`,
  `/studio/${app}/settings/basic`,
  `/studio/${app}/settings/appearance`,
  `/studio/${app}/advanced/dsl`,
]
const adminRoutes = [
  '/admin/apps',
  '/admin/users',
  '/admin/departments',
  '/admin/groups',
  '/admin/roles',
  '/admin/idp',
  '/admin/oauth-clients',
  '/admin/federation',
  '/admin/settings',
  '/admin/ai',
  '/admin/audit',
  '/admin/jobs',
  '/admin/system',
]
const meRoutes = ['/me/notifications', '/me/security', '/me/preferences', '/me/consents', '/me/connections', '/me/jobs']
const siteRoutes = (app: string, prefix: 'a' | 't') => [
  `/${prefix}/${app}/`,
  `/${prefix}/${app}/approvals`,
  `/${prefix}/${app}/notifications`,
  `/${prefix}/${app}/me`,
]

test('e2e 9：三种身份遍历控制台与站点路由，0 个与 ≥ 12 个应用的工作台 @real', async ({ page, baseURL }) => {
  test.setTimeout(600_000)
  const admin = await Session.login(baseURL ?? '', adminUser, adminPass)
  const stamp = Date.now().toString(36).slice(-5)
  let siteApp = ''
  try {
    // 构建者（app_creator）与终端用户（没有任何平台角色），起初都没有应用。
    const builderName = `smokeb${stamp}`
    const userName = `smokeu${stamp}`
    const builderId = await ensureUser(admin, builderName, BUILDER_PASS)
    const userId = await ensureUser(admin, userName, USER_PASS)
    await admin.confirmAndCall('platform.role.bind', { role: 'app_creator', subjectType: 'user', subjectId: builderId })

    // 平台管理员：至少 12 个应用（不足时补建空白应用）；其中一个模板应用作为站点，终端用户绑定为其使用者。
    siteApp = `smk${stamp}`
    await admin.confirmAndCall('platform.app.create', { key: siteApp, name: `冒烟-${stamp}`, template: 'expense' })
    await waitActive(admin, siteApp)
    const have = ((await admin.must('platform.app.list')).items as unknown[]).length
    for (let i = have; i < 12; i++) {
      const key = `smk${stamp}x${i}`
      await admin.confirmAndCall('platform.app.create', { key, name: `冒烟空白-${i}` })
      await waitActive(admin, key)
    }
    expect(((await admin.must('platform.app.list')).items as unknown[]).length).toBeGreaterThanOrEqual(12)
    await admin.confirmAndCall(`${siteApp}.role.bind`, { role: 'employee', subjectType: 'user', subjectId: userId })

    const errors = watchErrors(page)
    const login = new LoginPage(page)

    // ① 终端用户：0 个可构建的应用，"我的应用" 门户与站点。
    await login.goto('/')
    await login.login(userName, USER_PASS)
    await visit(page, ['/', ...meRoutes, ...siteRoutes(siteApp, 'a')])

    // ② 构建者：0 个应用的工作台；新建一个构建中应用后遍历构建工作室。
    await page.context().clearCookies()
    await login.goto('/')
    await login.login(builderName, BUILDER_PASS)
    await visit(page, ['/', '/new', '/new?mode=steps', '/templates', '/templates/expense'])
    const builder = await Session.login(baseURL ?? '', builderName, BUILDER_PASS)
    const own = `smkb${stamp}`
    try {
      await builder.confirmAndCall('platform.app.create', { key: own, name: `构建者-${stamp}`, stage: 'draft' })
      await waitActive(builder, own)
    } finally {
      await builder.dispose()
    }
    await visit(page, [...consoleRoutes(own), ...siteRoutes(own, 't')])

    // ③ 平台管理员：≥ 12 个应用的工作台、平台管理、个人设置、构建工作室与两个站点。
    await page.context().clearCookies()
    await login.goto('/')
    await login.login(adminUser, adminPass)
    await visit(page, ['/', ...adminRoutes, ...meRoutes, ...consoleRoutes(siteApp), ...siteRoutes(siteApp, 'a')])
    await visit(page, siteRoutes(siteApp, 't'))

    expect(errors, errors.join('\n')).toEqual([])
  } finally {
    await admin.dispose()
  }
})
