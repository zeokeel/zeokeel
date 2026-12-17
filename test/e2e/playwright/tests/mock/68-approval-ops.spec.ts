// 审批的异常处理（第 11.5.2 节第 7、9 条，第 12.3.7 节，ADR-110）：审批人转交、加签（桌面审批中心与移动端），
// 应用管理员在 "已挂起" 页签为找不到审批人的审批指定审批人；移动端显示挂起提示与 "我委托的" 页签。
// 后端能力见 mock/crm.ts（crm.approval.transfer / add_signer / reassign）。
import type { Page } from '@playwright/test'
import type { Args, MockBackend } from '../../mock/backend.ts'
import { newId } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

/** 张销售发起、王经理审批中的一条，与一条挂起（找不到审批人）的审批。 */
function seed(backend: MockBackend, crm: CrmScenario) {
  const { sales1, manager } = crm.users
  const at = (m: number) => new Date(Date.now() - m * 60_000).toISOString()
  const running = {
    id: newId(),
    recordId: newId(),
    initiator: sales1,
    assignee: manager,
    status: 'running' as const,
    taskId: newId(),
    taskStatus: 'pending' as const,
    values: {},
    createdAt: at(10),
  }
  const suspended = { ...running, id: newId(), taskId: newId(), status: 'suspended' as const, createdAt: at(5) }
  crm.approvals.set(running.id, running)
  crm.approvals.set(suspended.id, suspended)
  backend.on('platform.org.search', (a: Args) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  return { running, suspended }
}

const drawer = (page: Page) => page.locator('.ant-drawer').filter({ hasText: '审批详情' })

async function pick(page: Page, label: string, name: string) {
  const input = page.getByRole('combobox', { name: label, exact: true })
  await input.click()
  await input.fill(name.slice(0, 1))
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: name }).click()
}

test('转交：不能选发起人；选人并说明后转交，待办列表随之刷新 @mock', async ({ page, backend, crm, loginAs }) => {
  const { running } = seed(backend, crm)
  const oldTask = running.taskId
  await loginAs('manager1')
  await page.goto(`/a/crm/approvals?instance=${running.id}`)
  const d = drawer(page)
  await expect(d.locator('[data-action="approve"]')).toBeVisible()
  await d.locator('[data-action="transfer"]').click()
  const dlg = page.getByRole('dialog', { name: '转交给其他人处理' })
  await expect(dlg.getByText('转交后这条审批由对方处理')).toBeVisible()
  await expect(dlg.getByRole('button', { name: '确认转交' })).toBeDisabled()
  // 发起人不能接手
  await pick(page, '转交给', '张销售')
  await expect(dlg.getByText('不能选择发起人（张销售）')).toBeVisible()
  await expect(dlg.getByRole('button', { name: '确认转交' })).toBeDisabled()
  await pick(page, '转交给', '李销售')
  await dlg.getByLabel('转交说明').fill('下周出差，请李销售处理')
  await dlg.getByRole('button', { name: '确认转交' }).click()
  await expect(page.getByText('已转交给 李销售')).toBeVisible()
  expect(backend.callsOf('crm.approval.transfer').at(-1)?.args).toMatchObject({
    taskId: oldTask,
    to: crm.users.sales2.id,
    comment: '下周出差，请李销售处理',
  })
  // 我不再是审批人：详情不再显示处理按钮，待我审批列表刷新后没有这条
  await expect(d.locator('[data-action="approve"]')).toHaveCount(0)
  // 提示条可能挡住右上角的关闭按钮：用 Esc 关闭抽屉
  await page.keyboard.press('Escape')
  await expect(page.getByRole('tabpanel').getByText('大额商机审批')).toHaveCount(0)
})

test('加签：选两人、任一人同意即可，说明随请求提交 @mock', async ({ page, backend, crm, loginAs }) => {
  const { running } = seed(backend, crm)
  await loginAs('manager1')
  await page.goto(`/a/crm/approvals?instance=${running.id}`)
  await drawer(page).locator('[data-action="add-signer"]').click()
  const dlg = page.getByRole('dialog', { name: '加签：请其他人也审批' })
  await expect(dlg.getByRole('button', { name: '确认加签' })).toBeDisabled()
  await pick(page, '加签人', '李销售')
  await pick(page, '加签人', '管理员')
  await page.keyboard.press('Escape')
  await dlg.getByText('任一人同意即可').click()
  await dlg.getByLabel('加签说明').fill('请法务与财务把关付款条款')
  await dlg.getByRole('button', { name: '确认加签' }).click()
  await expect(page.getByText('已加签，2 人将在这一步之后审批')).toBeVisible()
  const args = backend.callsOf('crm.approval.add_signer').at(-1)?.args ?? {}
  expect(args).toMatchObject({ taskId: running.taskId, mode: 'any', comment: '请法务与财务把关付款条款' })
  expect([...(args.assignees as string[])].sort()).toEqual([crm.users.sales2.id, crm.users.admin.id].sort())
})

test('已挂起：只有应用管理员看到页签，指定审批人后审批继续 @mock', async ({ page, backend, crm, loginAs }) => {
  const { suspended } = seed(backend, crm)
  // 普通审批人没有 "已挂起" 页签
  await loginAs('manager1')
  await page.goto('/a/crm/approvals')
  await expect(page.getByRole('tab', { name: '待我审批' })).toBeVisible()
  await expect(page.getByRole('tab', { name: '已挂起' })).toHaveCount(0)

  await loginAs('admin')
  await page.goto('/a/crm/approvals?tab=suspended')
  await expect(page.getByRole('tab', { name: '已挂起' })).toHaveAttribute('aria-selected', 'true')
  expect(
    backend
      .callsOf('crm.approval.list_instances')
      .some((c) => c.args.role === 'all' && c.args.status === 'suspended'),
  ).toBe(true)
  const row = page.getByRole('tabpanel').locator('tbody tr').filter({ hasText: '大额商机审批' })
  await expect(row).toContainText('已挂起')
  await expect(row).toContainText('张销售')
  await row.click()
  const d = drawer(page)
  const alert = d.locator('[data-zk="approval-suspended"]')
  await expect(alert).toContainText('审批已暂停：没有找到审批人')
  await expect(alert).toContainText('「直属上级」这一步按规则没有可以审批的人')
  await alert.locator('[data-action="reassign"]').click()
  const dlg = page.getByRole('dialog', { name: '指定审批人' })
  await pick(page, '审批人', '王经理')
  await page.keyboard.press('Escape')
  await dlg.getByRole('button', { name: '确认指定' }).click()
  await expect(page.getByText('已指定审批人，审批继续进行')).toBeVisible()
  expect(backend.callsOf('crm.approval.reassign').at(-1)?.args).toMatchObject({
    id: suspended.id,
    assignees: [crm.users.manager.id],
  })
  await expect(d.locator('[data-zk="approval-suspended"]')).toHaveCount(0)
  // 提示条可能挡住右上角的关闭按钮：用 Esc 关闭抽屉
  await page.keyboard.press('Escape')
  await expect(page.getByRole('tabpanel').locator('tbody tr').filter({ hasText: '大额商机审批' })).toHaveCount(0)
})

test('移动端：转交与加签入口、挂起提示、我委托的页签 @mock', async ({ page, backend, crm, loginAs }) => {
  const { running, suspended } = seed(backend, crm)
  await page.setViewportSize({ width: 390, height: 844 })
  await loginAs('manager1')
  await page.goto(`/m/a/crm/approvals/${running.id}`)
  await expect(page.locator('[data-action="add-signer"]')).toBeVisible()
  await page.locator('[data-action="transfer"]').click()
  const popup = page.locator('[data-zk="ops-transfer"]')
  await expect(popup.getByText('转交给其他人处理')).toBeVisible()
  await popup.getByPlaceholder('搜索姓名').fill('李')
  await popup.getByText('李销售').click()
  await popup.getByPlaceholder('说明转交原因').fill('出差')
  await popup.locator('[data-action="confirm-transfer"]').click()
  await expect.poll(() => backend.callsOf('crm.approval.transfer').at(-1)?.args.to).toBe(crm.users.sales2.id)
  await expect(page.getByText('已转交给 李销售')).toBeVisible()

  // 发起人看挂起的审批：提示原因，不能指定审批人
  await loginAs('sales1')
  await page.goto(`/m/a/crm/approvals/${suspended.id}`)
  const notice = page.locator('[data-zk="approval-suspended"]')
  await expect(notice).toContainText('审批已暂停：没有找到审批人')
  await expect(notice).toContainText('已通知应用管理员指定审批人')
  await expect(page.locator('[data-action="reassign"]')).toHaveCount(0)

  // 我委托的页签
  await page.goto('/m/todo?tab=delegated')
  await expect(page.getByText('我委托的')).toBeVisible()
  await expect
    .poll(() => backend.callsOf('crm.approval.list_tasks').some((c) => c.args.delegated === true))
    .toBe(true)
})
