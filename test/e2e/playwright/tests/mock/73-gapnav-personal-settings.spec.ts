// 个人设置的入口（ADR-121）与修改密码（ADR-120）：门户用户的用户菜单、站点 "个人设置" 页、
// 移动端 "我的" 中的审批委托、通知设置、修改密码。
import type { Route } from '@playwright/test'
import { installPersonal } from '../../mock/gapnav.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('门户用户：头像菜单只有 设置 / 外观 / 退出；设置页左侧导航列出审批委托、通知设置、我的任务并能进入（ADR-351） @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  installPersonal(backend, Object.values(crm.users))
  await loginAs('sales1')
  await page.goto('/')
  await page.locator('.zk-user-button').click()
  const menu = page.getByRole('menu')
  await expect(menu.getByRole('menuitem', { name: /设置$/ }).first()).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: /外观/ })).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: /退出登录/ })).toBeVisible()
  // 原来平铺的个人设置不再出现在菜单里
  for (const name of ['安全设置', '我的授权', '审批委托', '通知设置', '我的任务'])
    await expect(menu.getByRole('menuitem', { name })).toHaveCount(0)
  await menu
    .getByRole('menuitem', { name: /^设置$|\s设置$/ })
    .first()
    .click()
  await expect(page).toHaveURL(/\/me$/)
  // 门户用户在个人设置里也有左侧导航
  const side = page.locator('[data-zk="app-sider"]')
  await expect(side).toBeVisible()
  await side.getByRole('link', { name: '审批委托' }).click()
  await expect(page).toHaveURL(/\/me\/delegate$/)
  await expect(page.getByText('委托只转一次')).toBeVisible()
  await side.getByRole('link', { name: '通知设置' }).click()
  await expect(page).toHaveURL(/\/me\/notification-settings$/)
  await expect(side.getByRole('link', { name: '我的任务' })).toBeVisible()
})

test('没有委托能力时设置页不显示审批委托 @mock', async ({ page, backend, crm, loginAs }) => {
  installPersonal(backend, Object.values(crm.users))
  backend.caps.delete('platform.delegate.set')
  await loginAs('sales1')
  await page.goto('/me')
  const side = page.locator('[data-zk="app-sider"]')
  await expect(side.getByRole('link', { name: '通知设置' })).toBeVisible()
  await expect(side.getByRole('link', { name: '审批委托' })).toHaveCount(0)
})

test('站点 "个人设置" 页：审批委托与通知设置带说明，链接到平台个人设置 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  installPersonal(backend, Object.values(crm.users))
  await loginAs('sales1')
  await page.goto('/a/crm/me')
  await expect(page.getByText('休假或出差时请同事代为审批')).toBeVisible()
  await expect(page.getByRole('link', { name: '导入导出与后台任务' })).toHaveAttribute('href', '/me/jobs')
  await page.getByRole('link', { name: '审批委托' }).click()
  await expect(page).toHaveURL(/\/me\/delegate$/)
})

test.describe('移动端 "我的"', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('通知设置切换即保存；审批委托新建与撤销 @mock', async ({ page, backend, crm, loginAs }) => {
    const { delegates } = installPersonal(backend, Object.values(crm.users))
    await loginAs('sales1')
    await page.goto('/m/me')
    const settings = page.locator('[data-zk="me-settings"]')
    await expect(settings).toContainText('审批委托')
    await expect(settings).toContainText('修改密码')

    await settings.getByText('通知设置').click()
    await expect(page).toHaveURL(/\/m\/me\/notification-settings$/)
    await page.getByRole('switch', { name: '提及 · 邮件' }).click()
    await expect.poll(() => backend.callsOf('platform.notification.preferences.set').length).toBe(1)
    expect(backend.callsOf('platform.notification.preferences.set')[0]?.args).toEqual({
      items: [{ kind: 'mention', channels: ['email'] }],
    })
    await expect(page.getByRole('switch', { name: '提及 · 邮件' })).toBeChecked()

    await page.goto('/m/me/delegate')
    await expect(page.getByText('还没有设置委托')).toBeVisible()
    await page.getByRole('button', { name: '新建委托' }).click()
    await page.getByRole('button', { name: '保存委托' }).click()
    await expect(page.getByText('请选择受托人')).toBeVisible()
    await page.getByPlaceholder('搜索同事姓名').fill('李销售')
    await page.locator('[data-zk="delegate-candidate"]').filter({ hasText: '李销售' }).click()
    await page.getByText('开始时间').click()
    await page.getByRole('button', { name: '确定' }).click()
    await page.getByText('结束时间').click()
    await page.getByRole('button', { name: '确定' }).click()
    await page.getByPlaceholder('例如：年假').fill('年假')
    await page.getByRole('button', { name: '保存委托' }).click()
    await expect.poll(() => backend.callsOf('platform.delegate.set').length).toBe(1)
    const args = backend.callsOf('platform.delegate.set')[0]?.args ?? {}
    expect(args.delegateId).toBe(crm.users.sales2.id)
    expect(args.reason).toBe('年假')
    expect(new Date(String(args.endsAt)).getTime()).toBeGreaterThan(new Date(String(args.startsAt)).getTime())
    const item = page.locator('[data-zk="delegate-item"]')
    await expect(item).toContainText('交给 李销售')
    await expect(item).toContainText('生效中')
    await item.getByRole('button', { name: '撤销' }).click()
    await page.getByRole('button', { name: '确定' }).click()
    await expect.poll(() => delegates.length).toBe(0)
  })

  test('修改密码：前端检查两次输入一致，提交到 /auth/password @mock', async ({ page, backend, crm, loginAs }) => {
    installPersonal(backend, Object.values(crm.users))
    const bodies: unknown[] = []
    await page.route('**/auth/password', async (route: Route) => {
      bodies.push(route.request().postDataJSON())
      await route.fulfill({ status: 200, contentType: 'application/json', body: '{"status":"ok"}' })
    })
    await loginAs('sales1')
    await page.goto('/m/me')
    await page.locator('[data-zk="me-settings"]').getByText('修改密码').click()
    await expect(page).toHaveURL(/\/m\/me\/password$/)
    await page.getByRole('textbox', { name: '当前密码' }).fill('old-password-1')
    await page.getByRole('textbox', { name: '新密码', exact: true }).fill('new-password-123')
    await page.getByRole('textbox', { name: '再次输入新密码' }).fill('new-password-124')
    await page.getByRole('button', { name: '确认修改' }).click()
    await expect(page.getByRole('alert')).toContainText('两次输入的新密码不一致')
    expect(bodies).toEqual([])
    await page.getByRole('textbox', { name: '再次输入新密码' }).fill('new-password-123')
    await page.getByRole('button', { name: '确认修改' }).click()
    await expect.poll(() => bodies.length).toBe(1)
    expect(bodies[0]).toEqual({ currentPassword: 'old-password-1', newPassword: 'new-password-123' })
    await expect(page.getByText('密码已修改')).toBeVisible()
  })
})
