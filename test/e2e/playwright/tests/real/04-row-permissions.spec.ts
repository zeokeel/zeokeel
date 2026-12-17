// 第 17.3 节第 4 条（真实后端）：销售只能看到自己的商机，经理能看到下属的；对不可见记录的直接访问返回 404。
import { ObjectListPage, RecordDetailPage } from '../../pages/index.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

test('路径 4：销售看自己的、经理看下属的，不可见记录 404 @real', async ({ page, loginAs, world }) => {
  void world
  const stamp = Date.now().toString(36)
  const s1 = await loginAs('sales1', PASSWORDS.sales1)
  const s2 = await loginAs('sales2', PASSWORDS.sales2)
  const c1 = await s1.must('crm.customer.create', { name: `权限客户1-${stamp}` })
  const c2 = await s2.must('crm.customer.create', { name: `权限客户2-${stamp}` })
  const own = await s1.must('crm.opportunity.create', { name: `销售1商机-${stamp}`, customer: c1.id })
  const other = await s2.must('crm.opportunity.create', { name: `销售2商机-${stamp}`, customer: c2.id })

  // 销售 1：界面列表只有自己的；直接访问销售 2 的记录 404
  await loginAs('sales1', PASSWORDS.sales1)
  const list = new ObjectListPage(page, 'crm', 'opportunity')
  await list.goto()
  await expect(list.row(`销售1商机-${stamp}`)).toBeVisible()
  await expect(list.row(`销售2商机-${stamp}`)).toHaveCount(0)
  const detail = new RecordDetailPage(page)
  let resp = page.waitForResponse((r) => r.url().endsWith('/api/call/crm.opportunity.get'))
  await detail.goto('crm', 'opportunity', String(other.id))
  expect((await resp).status()).toBe(404)
  await expect(detail.error()).toBeVisible()
  expect((await s1.call('crm.opportunity.get', { id: other.id })).status).toBe(404)

  // 经理（sales1 的直属上级）：看得到下属的，看不到非下属的
  await loginAs('manager1', PASSWORDS.manager1)
  await list.goto()
  await expect(list.row(`销售1商机-${stamp}`)).toBeVisible()
  await expect(list.row(`销售2商机-${stamp}`)).toHaveCount(0)
  await detail.goto('crm', 'opportunity', String(own.id))
  await expect(detail.title()).toHaveText(`销售1商机-${stamp}`)
  resp = page.waitForResponse((r) => r.url().endsWith('/api/call/crm.opportunity.get'))
  await detail.goto('crm', 'opportunity', String(other.id))
  expect((await resp).status()).toBe(404)
})
