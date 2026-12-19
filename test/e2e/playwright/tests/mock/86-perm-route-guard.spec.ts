// 统一权限集与路由守卫（第 12.11.5 节，ADR-232）：入口、页面按 platform.me.permissions 判断，不按角色名。
// 无权访问的页面显示业务语言的 "无权访问"、不挂载页面、不发管理请求；应用业务管理员只看到 "应用设置"。
import { PermScenario } from '../../mock/perm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

/** 管理类请求：普通员工访问管理页时一个都不应发出。 */
const ADMIN_CALL = /^platform\.(user\.list|group\.|department\.|role\.|template\.|org\.tree|app\.assign_owner)/

test('普通员工访问 /admin/users 与 /templates：显示无权访问，不发管理请求 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const urls: string[] = []
  page.on('request', (r) => urls.push(r.url()))
  await loginAs('sales1')
  for (const path of ['/admin/users', '/templates']) {
    await page.goto(path)
    const denied = page.locator('[data-zk="access-denied"]')
    await expect(denied).toBeVisible()
    await expect(denied).toContainText('你没有权限访问这个页面')
    await expect(denied).toContainText('需要权限？请联系平台管理员')
    await expect(denied.getByRole('link', { name: '回到首页' })).toBeVisible()
  }
  // 页面未挂载：没有管理请求，也没有被后端拒绝的请求
  const mine = backend.calls.filter((c) => c.user === 'sales1')
  expect(mine.filter((c) => ADMIN_CALL.test(c.capability)).map((c) => c.capability)).toEqual([])
  expect(mine.filter((c) => c.status === 403).map((c) => c.capability)).toEqual([])
  expect(urls.filter((u) => /\/api\/templates/.test(u))).toEqual([])
  // 导航中也没有这些入口
  await page.goto('/')
  await expect(page.locator('a[href="/admin/users"]')).toHaveCount(0)
  await expect(page.locator('a[href="/templates"]')).toHaveCount(0)
})

test('应用业务管理员：看不到模板库与构建工作台，应用内入口是 "应用设置"（角色与成员、运行记录）@mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const perm = new PermScenario(backend, crm)
  perm.access.set('sales1', 'biz_admin')
  await loginAs('sales1')
  await page.goto('/')
  await expect(page.locator('a[href="/templates"]')).toHaveCount(0)
  // 构建工作台（草稿、测试版）不可进入
  await page.goto('/studio/crm/model')
  await expect(page.locator('[data-zk="access-denied"]')).toBeVisible()
  await expect(page.locator('[data-zk="access-denied"]')).toContainText('需要权限？请联系该应用的负责人')
  expect(backend.calls.filter((c) => c.user === 'sales1' && /\.draft\.|testenv/.test(c.capability))).toEqual([])
  // 应用设置：只有角色与成员、运行记录
  await page.goto('/studio/crm')
  await expect(page).toHaveURL(/\/studio\/crm\/roles$/)
  // 第六轮外壳的工作台侧栏不再是 antd Layout.Sider（aside.zk-sider，ADR-351）
  const sider = page.locator('aside.zk-sider')
  await expect(sider).toContainText('应用设置')
  await expect(sider.getByRole('menuitem')).toHaveText(['角色与成员', '运行记录'])
  await expect(page.locator('[data-role="sales"]')).toBeVisible()
})

for (const [who, access, shown, hidden, target] of [
  ['业务管理员', 'biz_admin', '应用设置', '进入构建工作室', /\/studio\/crm\/roles$/],
  ['开发者', 'developer', '进入构建工作室', '应用设置', /\/studio\/crm$/],
] as const) {
  test(`站点外壳：${who}的用户菜单是 "${shown}" @mock`, async ({ page, backend, crm, loginAs }) => {
    const perm = new PermScenario(backend, crm)
    perm.access.set('sales1', access)
    await loginAs('sales1')
    await page.goto('/a/crm')
    // 个人菜单在侧栏底部（ADR-424）；本应用的入口作为追加项
    await page.locator('[data-zk="sidebar-dock"] [data-action="user-menu"]').click()
    await expect(page.getByRole('menuitem', { name: hidden })).toHaveCount(0)
    await page.getByRole('menuitem', { name: shown }).click()
    await expect(page).toHaveURL(target)
  })
}

test('分级管理员：导航只有范围内的管理入口，范围外页面无权访问 @mock', async ({ page, backend, crm, loginAs }) => {
  const { manager } = crm.users
  const me = backend.caps.get('platform.user.me')
  backend.on('platform.user.me', (a, ctx) => ({
    ...(me?.handler(a, ctx) as Record<string, unknown>),
    ...(ctx.user.id === manager.id
      ? { platformRoles: ['org_admin'], adminScope: [{ id: 'dep_a', name: 'A 公司' }] }
      : {}),
  }))
  backend.on('platform.user.list', () => ({ items: [] }))
  await loginAs(manager.username)
  await page.goto('/admin/users')
  await expect(page.locator('[data-zk="access-denied"]')).toHaveCount(0)
  // 统一外壳按需加载：等管理分组导航出现
  await expect(page.locator('[data-zk="admin-nav"] a[href^="/admin/"]').first()).toBeVisible()
  const adminLinks = await page
    .locator('nav a[href^="/admin/"]')
    .evaluateAll((as) => as.map((a) => a.getAttribute('href')))
  // 第 8.11 节：分级管理员 = 人员、部门、用户组、平台角色、MCP、技能、计费、用量、审计（计费与用量在 "模型与计费" /admin/models 入口下，第 12.11.1 节）
  expect(adminLinks.length).toBeGreaterThan(0)
  for (const href of adminLinks) {
    expect(href).toMatch(/^\/admin\/(users|departments|groups|roles|mcp|skills|models|billing|usage|audit)\b/)
  }
  await expect(page.locator('a[href="/templates"]')).toHaveCount(0)
  for (const path of ['/admin/companies', '/admin/apps', '/admin/runtime']) {
    await page.goto(path)
    await expect(page.locator('[data-zk="access-denied"]')).toBeVisible()
  }
})
