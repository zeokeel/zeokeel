// 第 12.10.4 节：每个列表、待办都必须有空状态（插图 + 一句话说明），不允许只显示 "暂无数据"；
// 第 12.3.5 / 12.12.2 节：应用站点的待办页统一叫 "我的待办"（曾经同一页面被叫作 "审批中心"、"我的审批"、"我的待办"）。
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('我的待办：标题统一、按页签给出空状态说明，?tab= 可直达页签 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.approval.list_tasks', () => ({ items: [] }))
  backend.on('crm.approval.list_instances', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/a/crm/approvals')

  const main = page.locator('main')
  await expect(main.getByText('我的待办', { exact: true }).first()).toBeVisible()
  await expect(page.getByRole('tab', { name: '待我审批' })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByText('审批中心')).toHaveCount(0)
  const empty = page.getByRole('tabpanel').locator('[data-zk="empty"]')
  await expect(empty).toContainText('没有需要你处理的审批')
  await expect(page.getByText('暂无数据')).toHaveCount(0)

  // 切换页签写入地址，刷新后仍停在该页签
  await page.getByRole('tab', { name: '我发起的' }).click()
  await expect(page).toHaveURL(/tab=initiated/)
  await page.reload()
  await expect(page.getByRole('tab', { name: '我发起的' })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('tabpanel').locator('[data-zk="empty"]')).toContainText('你还没有发起过审批')
})

test('通知：空列表显示空状态，只看未读时文案相应变化 @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/me/notifications')
  const empty = page.locator('[data-zk="empty"]')
  await expect(empty).toContainText('暂时没有通知')
  await expect(page.getByText('暂无数据')).toHaveCount(0)
  await page.getByRole('switch').click()
  await expect(empty).toContainText('没有未读通知')
})
