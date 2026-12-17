// 第 17.3 节第 4 条：销售只能看到自己的商机，经理能看到下属的；对不可见记录的直接访问返回 404。
import { PASSWORD } from '../../mock/crm.ts'
import { ObjectListPage, RecordDetailPage, Shell } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('路径 4：销售看自己的、经理看下属的，不可见记录 404 @mock', async ({ page, crm, loginAs }) => {
  const own = crm.findByName('opportunity', '甲公司扩容') // sales1
  const other = crm.findByName('opportunity', '乙公司续约') // sales2（不是经理的下属）
  const managers = crm.findByName('opportunity', '经理自建商机') // manager1

  await loginAs('sales1')
  const list = new ObjectListPage(page, 'crm', 'opportunity')
  await list.goto()
  await expect(list.rows()).toHaveCount(1)
  await expect(list.row('甲公司扩容')).toBeVisible()

  // 直接访问别人的记录：get 返回 404
  const detail = new RecordDetailPage(page)
  for (const rec of [other, managers]) {
    const resp = page.waitForResponse((r) => r.url().endsWith('/api/call/crm.opportunity.get'))
    await detail.goto('crm', 'opportunity', rec.id)
    expect((await resp).status()).toBe(404)
    await expect(detail.error()).toBeVisible()
    await expect(page.getByText(String(rec.name))).toHaveCount(0)
  }

  // 经理：自己的 + 下属（sales1）的，看不到非下属（sales2）的
  await new Shell(page).switchUser('manager1', PASSWORD)
  await list.goto()
  await expect(list.rows()).toHaveCount(2)
  await expect(list.row('甲公司扩容')).toBeVisible()
  await expect(list.row('经理自建商机')).toBeVisible()
  await expect(list.row('乙公司续约')).toHaveCount(0)
  await detail.goto('crm', 'opportunity', own.id)
  await expect(detail.title()).toHaveText('甲公司扩容')
  const resp = page.waitForResponse((r) => r.url().endsWith('/api/call/crm.opportunity.get'))
  await detail.goto('crm', 'opportunity', other.id)
  expect((await resp).status()).toBe(404)
  await expect(detail.error()).toBeVisible()
})
