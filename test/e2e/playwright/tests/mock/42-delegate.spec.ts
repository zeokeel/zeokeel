// 个人设置 → 审批委托（platform.delegate.*，ADR-075）：设置委托期间与受托人、委托不传递的提示、
// 把现有待办转给受托人、撤销（第 12 章）。
import type { Args } from '../../mock/backend.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const day = 86_400_000
const at = (offsetDays: number) => new Date(Date.now() + offsetDays * day).toISOString()

test('审批委托：新建、受托人也在休假时提示、转交现有待办与撤销 @mock', async ({ page, backend, crm, loginAs }) => {
  const { sales1, sales2, manager } = crm.users
  const mine: Array<Record<string, unknown>> = [
    { id: 'd-old', userId: sales1.id, delegateId: manager.id, startsAt: at(-30), endsAt: at(-20), reason: '出差' },
  ]
  backend.on('platform.delegate.list', (a: Args, ctx) => {
    // 李销售（受托人）自己在未来一段时间也委托了别人
    if (a.userId === sales2.id)
      return { items: [{ id: 'd-x', userId: sales2.id, delegateId: manager.id, startsAt: at(-1), endsAt: at(60) }] }
    return { items: mine.filter((d) => d.userId === ctx.user.id) }
  })
  backend.on('platform.delegate.set', (a: Args, ctx) => {
    const d = { id: `d-${mine.length}`, userId: ctx.user.id, ...a }
    mine.push(d)
    return { id: d.id }
  })
  backend.on('platform.delegate.apply', () => ({ moved: 3 }))
  backend.on('platform.delegate.revoke', (a: Args) => {
    mine.splice(
      mine.findIndex((d) => d.id === a.id),
      1,
    )
    return {}
  })
  backend.on('platform.org.search', (a: Args) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  await loginAs('sales1')
  await page.goto('/me')
  await page.getByRole('link', { name: '审批委托' }).first().click()
  await expect(page).toHaveURL(/\/me\/delegate$/)
  await expect(page.getByText('委托只转一次')).toBeVisible()
  // 已结束的委托在列表最后，不能再操作
  await expect(page.getByText('已结束')).toBeVisible()

  await page.getByLabel('受托人').click()
  await page.getByLabel('受托人').fill('李销售')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '李销售' }).click()
  await expect(page.locator('[data-zk="delegate-chain-warning"]')).toHaveCount(0)
  const start = new Date(Date.now() - 3_600_000)
  const end = new Date(Date.now() + 7 * day)
  const fmt = (d: Date) => {
    const p = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:00:00`
  }
  await page.getByPlaceholder('开始日期').click()
  await page.getByPlaceholder('开始日期').fill(fmt(start))
  await page.getByPlaceholder('开始日期').press('Enter')
  await page.getByPlaceholder('结束日期').fill(fmt(end))
  await page.getByPlaceholder('结束日期').press('Enter')
  // 受托人在这段时间也委托了别人：提示委托不会再次转交
  await expect(page.locator('[data-zk="delegate-chain-warning"]')).toContainText('李销售 在这段时间也设置了委托')
  await page.getByLabel('原因（可选）').fill('年假')
  await page.getByRole('button', { name: '保存委托' }).click()
  await expect.poll(() => backend.callsOf('platform.delegate.set').length).toBe(1)
  const args = backend.callsOf('platform.delegate.set')[0]?.args ?? {}
  expect(args.delegateId).toBe(sales2.id)
  expect(args.reason).toBe('年假')
  expect(args.apps).toBeUndefined()

  const item = page.locator('.ant-list-item').filter({ hasText: '交给 李销售' })
  await expect(item).toContainText('生效中')
  await item.getByRole('button', { name: '把现有待办也转给 TA' }).click()
  await page
    .getByRole('button', { name: /确\s*定|OK/ })
    .last()
    .click()
  await expect(page.getByText('已转交 3 个待办')).toBeVisible()
  await (await rowMenuItem(page, item, '撤销')).click()
  await page
    .getByRole('button', { name: /确\s*定|OK/ })
    .last()
    .click()
  await expect(page.getByText('委托已撤销')).toBeVisible()
  await expect(page.locator('.ant-list-item').filter({ hasText: '交给 李销售' })).toHaveCount(0)
})

test('平台管理员替员工设置审批委托 @mock', async ({ page, backend, crm, loginAs }) => {
  const { sales1, sales2 } = crm.users
  const user = (u: typeof sales1) => ({
    id: u.id,
    username: u.username,
    displayName: u.displayName,
    status: 'active',
    managerId: null,
    isService: false,
    departments: [],
    positions: [],
    level: 0,
  })
  const set: Array<Record<string, unknown>> = []
  backend.on('platform.user.list', () => ({ items: [user(sales1), user(sales2)] }))
  backend.on('platform.delegate.list', (a: Args) => ({ items: set.filter((d) => d.userId === a.userId) }))
  backend.on('platform.delegate.set', (a: Args) => {
    set.push({ id: `d-${set.length}`, ...a })
    return { id: `d-${set.length - 1}` }
  })
  backend.on('platform.org.search', (a: Args) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  await loginAs('admin')
  await page.goto('/admin/users')
  await (await rowMenuItem(page, page.getByRole('row').filter({ hasText: sales1.displayName }), '审批委托')).click()
  const drawer = page.getByRole('dialog')
  await expect(drawer).toContainText(`为 ${sales1.displayName} 新建委托`)
  await drawer.getByLabel('受托人').click()
  await drawer.getByLabel('受托人').fill('李销售')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '李销售' }).click()
  const p = (n: number) => String(n).padStart(2, '0')
  const fmt = (d: Date) => `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:00:00`
  await drawer.getByPlaceholder('开始日期').click()
  await drawer.getByPlaceholder('开始日期').fill(fmt(new Date(Date.now() + day)))
  await drawer.getByPlaceholder('开始日期').press('Enter')
  await drawer.getByPlaceholder('结束日期').fill(fmt(new Date(Date.now() + 5 * day)))
  await drawer.getByPlaceholder('结束日期').press('Enter')
  await drawer.getByRole('button', { name: '保存委托' }).click()
  await expect.poll(() => backend.callsOf('platform.delegate.set').length).toBe(1)
  expect(backend.callsOf('platform.delegate.set')[0]?.args).toMatchObject({ userId: sales1.id, delegateId: sales2.id })
  await expect(drawer.locator('.ant-list-item').filter({ hasText: '交给 李销售' })).toContainText('未开始')
})
