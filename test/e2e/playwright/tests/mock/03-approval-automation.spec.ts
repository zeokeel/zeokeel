// 第 17.3 节第 3 条：商机赢单触发审批 → 审批人同意 → 状态变更 → 自动化流程创建合同。
import { PASSWORD } from '../../mock/crm.ts'
import { ApprovalCenterPage, fillDate, ObjectListPage, RecordDetailPage, Shell } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('路径 3：赢单触发审批 → 经理同意 → 赢单 → 自动创建合同 @mock', async ({ page, crm, loginAs }) => {
  const opp = crm.findByName('opportunity', '甲公司扩容')
  await loginAs('sales1')
  const detail = new RecordDetailPage(page)
  await detail.goto('crm', 'opportunity', opp.id)
  await expect(detail.title()).toHaveText('甲公司扩容')

  // 赢单需要填写赢单日期（requiredFields），金额 ≥ 50 万进入审批
  await detail.runTransition('win', (form) => fillDate(form, '赢单日期', '2026-12-11'))
  await expect(page.getByText('已提交审批')).toBeVisible()
  expect(crm.approvals.size).toBe(1)
  expect(opp.stage).toBe('negotiating')

  // 审批期间记录锁定：再次赢单提示锁定
  await detail.runTransition('win', (form) => fillDate(form, '赢单日期', '2026-12-11'))
  await expect(page.getByText('记录正在审批中，暂不能修改').first()).toBeVisible()

  // 经理在首页看到待办，在审批中心同意
  const shell = new Shell(page)
  await shell.switchUser('manager1', PASSWORD)
  // 待办项显示审批标题（list_tasks 不含记录标题，第 10.4.2 节），链接到该审批实例
  const [approval] = [...crm.approvals.values()]
  // 首页（AI 首页，ADR-440）待办条 "待我审批" 为 1；待办中心的条目链接进入应用站点的审批中心
  await expect(page.locator('[data-zk="home-todo-tile"][data-key="approval"] .zk-home-num')).toHaveText('1')
  await page.goto('/todo')
  const todo = page.locator('[data-zk="todo-center"]').getByRole('link', { name: /大额商机审批/ })
  await expect(todo).toBeVisible()
  await expect(todo).toHaveAttribute('href', `/a/crm/approvals?instance=${approval?.id}`)
  const center = new ApprovalCenterPage(page, 'crm')
  await center.goto()
  // 详情中的关联记录摘要为该商机
  await center.approve('大额商机审批', '同意，尽快签约', '甲公司扩容')
  expect(approval?.comment).toBe('同意，尽快签约')

  // 状态变更为赢单
  await detail.goto('crm', 'opportunity', opp.id)
  await expect(page.getByText('赢单', { exact: true }).first()).toBeVisible()
  expect(opp.stage).toBe('won')
  expect(opp.won_date).toBe('2026-12-11')

  // 自动化流程创建了合同，负责人为商机负责人；经理（上级）可见
  const contracts = new ObjectListPage(page, 'crm', 'contract')
  await contracts.goto()
  await expect(contracts.row('甲公司扩容合同')).toBeVisible()
  expect(crm.findByName('contract', '甲公司扩容合同').owner_id).toBe(crm.users.sales1.id)
})
