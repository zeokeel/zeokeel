// M3 审批（第 12.3.7 节、第 12.6 节，ADR-072～075）：审批链展示（逐级上级、并行会签 / 或签进度、抄送、还没轮到的步骤、
// 委托代审标识）、退回到任意已完成节点、审批人填写字段（必填提示）、抄送我的页签与移动端审批链。
// 后端能力在 spec 内模拟：覆盖 crm.approval.list_tasks / get / decide，新增 crm.approval.return_to。
import type { Args, MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const CLAIM = 'i-claim-0001'
const CFO_CLAIM = 'i-claim-0002'

/** 报销审批：逐级上级两级已同意 → 部门与财务并行会审（财务或签，王经理是财务之一，代张销售审批）→ CFO 还没轮到。 */
function install(backend: MockBackend, crm: CrmScenario) {
  const { admin, sales1, sales2, manager } = crm.users
  const state = { returnedTo: '', decided: undefined as Args | undefined }
  const steps = [
    {
      name: 'line_managers#1',
      title: '直属上级逐级审批',
      chainOf: 'line_managers',
      chainLevel: 1,
      mode: 'single',
      assignees: [{ kind: 'managerChain', value: 'self.owner_id' }],
      status: 'done',
    },
    {
      name: 'line_managers#2',
      title: '直属上级逐级审批',
      chainOf: 'line_managers',
      chainLevel: 2,
      mode: 'single',
      assignees: [{ kind: 'managerChain', value: 'self.owner_id' }],
      status: 'done',
    },
    {
      name: 'dept_and_finance',
      title: '部门与财务会审',
      mode: 'single',
      assignees: [],
      join: 'all',
      parallel: [
        { name: 'dept', title: '部门负责人', mode: 'single', status: 'done', assignees: [] },
        { name: 'finance', title: '财务', mode: 'any', status: 'active', assignees: [] },
      ],
      cc: [{ kind: 'field', value: 'owner_id' }],
      ccOn: 'finished',
      status: 'active',
    },
    {
      name: 'cfo',
      title: 'CFO 审批',
      mode: 'single',
      conditional: true,
      assignees: [{ kind: 'position', value: 'CFO' }],
      editableFields: ['pay_date'],
      status: 'pending',
    },
  ]
  const at = '2026-12-10T02:00:00Z'
  const task = (taskId: string, step: string, assigneeId: string, status: string, extra: Args = {}) => ({
    taskId,
    instanceId: CLAIM,
    step,
    assigneeId,
    status,
    createdAt: at,
    ...extra,
  })
  const claimTasks = () => [
    task('t1', 'line_managers#1', sales2.id, 'approved', { comment: '情况属实', decidedAt: at }),
    task('t2', 'line_managers#2', admin.id, 'approved', { decidedAt: at }),
    task('t3', 'dept_and_finance', admin.id, 'approved', { branch: 'dept', decidedAt: at }),
    task('t4', 'dept_and_finance', manager.id, 'pending', { branch: 'finance', delegatedFrom: sales1.id }),
    task('t5', 'dept_and_finance', sales2.id, 'pending', { branch: 'finance' }),
    task('t6', 'dept_and_finance', sales1.id, 'pending', { kind: 'cc' }),
  ]
  const inst = (id: string, currentStep: string) => ({
    id,
    approval: 'claim_approval',
    title: '报销审批',
    status: 'running',
    currentStep,
    initiatorId: sales1.id,
    objectId: 'obj_expense_claim',
    recordId: `rec-${id}`,
    createdAt: '2026-12-09T08:00:00Z',
  })
  const listItem = (t: Args, instance: Args) => ({
    ...t,
    approval: instance.approval,
    title: instance.title,
    initiatorId: instance.initiatorId,
    objectId: instance.objectId,
    recordId: instance.recordId,
  })

  backend.on('crm.approval.list_tasks', (a) => {
    if (a.kind === 'cc') {
      return {
        items: [listItem({ ...task('c9', 'cfo', manager.id, 'pending'), kind: 'cc' }, inst(CFO_CLAIM, 'cfo'))],
        hasMore: false,
      }
    }
    return {
      items: [
        listItem(
          task('t4', 'dept_and_finance', manager.id, 'pending', { delegatedFrom: sales1.id }),
          inst(CLAIM, 'dept_and_finance'),
        ),
        listItem({ ...task('k1', 'cfo', manager.id, 'pending'), instanceId: CFO_CLAIM }, inst(CFO_CLAIM, 'cfo')),
      ],
      hasMore: false,
    }
  })
  backend.on('crm.approval.get', (a) => {
    if (a.id === CFO_CLAIM) {
      return {
        instance: inst(CFO_CLAIM, 'cfo'),
        steps: steps.map((s) => (s.name === 'cfo' ? { ...s, status: 'active' } : { ...s, status: 'done' })),
        tasks: [{ ...task('k1', 'cfo', manager.id, 'pending'), instanceId: CFO_CLAIM }],
        fieldSchema: {
          type: 'object',
          required: ['pay_date'],
          properties: {
            pay_method: { type: 'string', title: '付款方式', enum: ['bank', 'cash'] },
            pay_date: { type: 'string', format: 'date', title: '付款日期' },
          },
        },
        record: { id: `rec-${CFO_CLAIM}`, title: '差旅报销', payable: '68000.00' },
      }
    }
    return {
      instance: inst(CLAIM, 'dept_and_finance'),
      steps,
      tasks: claimTasks(),
      returnTargets: [{ step: 'initiator' }, { step: 'line_managers#1' }, { step: 'line_managers#2' }],
      record: { id: `rec-${CLAIM}`, title: '差旅报销', payable: '12000.00' },
    }
  })
  backend.on('crm.approval.return_to', (a) => {
    state.returnedTo = String(a.step)
    return { status: 'running' }
  })
  backend.on('crm.approval.decide', (a) => {
    state.decided = a
    return { status: 'running' }
  })
  return state
}

const drawer = (page: import('@playwright/test').Page) => page.locator('.ant-drawer').filter({ hasText: '审批详情' })

test('审批链：逐级上级、并行分支或签进度、抄送、还没轮到的步骤、委托代审 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  install(backend, crm)
  await loginAs('manager1')
  await page.goto(`/a/crm/approvals?instance=${CLAIM}`)
  const d = drawer(page)
  const flow = d.locator('[data-zk="approval-flow"]')
  await expect(flow).toBeVisible()
  // 发起
  await expect(flow.getByText('提交申请')).toBeVisible()
  await expect(flow.getByText('张销售').first()).toBeVisible()
  // 逐级上级：每级一行，谁审过、意见
  const chain = flow.locator('[data-flow-node="line_managers"]')
  await expect(chain).toHaveAttribute('data-state', 'done')
  await expect(chain.getByText('第 1 级')).toBeVisible()
  await expect(chain.getByText('第 2 级')).toBeVisible()
  await expect(chain.getByText('情况属实')).toBeVisible()
  // 并行：汇合方式、分支状态、或签进度；我在审，代张销售审批
  const par = flow.locator('[data-flow-node="dept_and_finance"]')
  await expect(par.getByText('并行审批：全部分支通过后进入下一步')).toBeVisible()
  await expect(par.locator('[data-lane="dept"]')).toHaveAttribute('data-state', 'done')
  const fin = par.locator('[data-lane="finance"]')
  await expect(fin.getByText('或签：任一人同意即可 · 0/2 人已同意')).toBeVisible()
  await expect(fin.locator('[data-zk="flow-me"]')).toContainText('王经理（我）')
  await expect(fin.locator('[data-zk="delegated-from"]')).toHaveText('代 张销售 审批（委托）')
  // 抄送
  await expect(par.locator('[data-zk="flow-cc"]')).toContainText('审批结束后抄送')
  await expect(par.locator('[data-zk="flow-cc"]')).toContainText('未读')
  // 还没轮到
  const cfo = flow.locator('[data-flow-node="cfo"]')
  await expect(cfo).toHaveAttribute('data-state', 'pending')
  await expect(cfo.getByText('「CFO」岗位')).toBeVisible()
  await expect(cfo.getByText('还没轮到')).toBeVisible()
  await expect(cfo.getByText(/满足条件时才需审批/)).toBeVisible()
  // 委托代审提示
  await expect(d.locator('[data-zk="my-delegated"]')).toContainText('这条审批原本由 张销售 处理')
  // 内部名不出现
  await expect(flow).not.toContainText('managerChain')
  await expect(flow).not.toContainText('line_managers#')
})

test('退回到任意已完成节点：选择逐级审批的第 1 级并说明原因 @mock', async ({ page, backend, crm, loginAs }) => {
  const state = install(backend, crm)
  await loginAs('manager1')
  await page.goto(`/a/crm/approvals?instance=${CLAIM}`)
  const d = drawer(page)
  await d.locator('[data-action="return"]').click()
  const dlg = page.getByRole('dialog', { name: '退回到哪一步' })
  await expect(dlg.getByText('退回给发起人（张销售）修改后重新提交')).toBeVisible()
  await expect(dlg.getByText('「直属上级逐级审批」第 2 级')).toBeVisible()
  await expect(dlg.getByRole('button', { name: '确认退回' })).toBeDisabled()
  await dlg.getByText('「直属上级逐级审批」第 1 级').click()
  await dlg.getByLabel('退回原因').fill('发票抬头不对，请上级重新确认')
  await dlg.getByRole('button', { name: '确认退回' }).click()
  await expect.poll(() => state.returnedTo).toBe('line_managers#1')
  await expect(page.getByText('已退回')).toBeVisible()
  const call = backend.callsOf('crm.approval.return_to').at(-1)
  expect(call?.args).toMatchObject({ taskId: 't4', step: 'line_managers#1', comment: '发票抬头不对，请上级重新确认' })
})

test('审批人填写字段：未填必填项时提示，填写后随同意提交 @mock', async ({ page, backend, crm, loginAs }) => {
  const state = install(backend, crm)
  await loginAs('manager1')
  await page.goto(`/a/crm/approvals?instance=${CFO_CLAIM}`)
  const d = drawer(page)
  const fields = d.locator('[data-zk="approver-fields"]')
  await expect(fields.getByText('需要你填写')).toBeVisible()
  await d.locator('[data-action="approve"]').click()
  await expect(d.getByRole('alert')).toContainText('请先填写：付款日期')
  expect(backend.callsOf('crm.approval.decide')).toHaveLength(0)
  // 不能退回（后端没有给出可退回节点）
  await expect(d.locator('[data-action="return"]')).toHaveCount(0)
  const date = fields.getByLabel('付款日期')
  await date.click()
  await date.fill('2026-12-20')
  await date.press('Enter')
  await d.locator('[data-action="approve"]').click()
  await expect.poll(() => state.decided?.fieldValues).toEqual({ pay_date: '2026-12-20' })
  expect(state.decided).toMatchObject({ taskId: 'k1', decision: 'approve' })
})

test('抄送我的：列表单独一个页签，状态为未读 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('manager1')
  await page.goto('/a/crm/approvals?tab=cc')
  await expect(page.getByRole('tab', { name: '抄送我的' })).toHaveAttribute('aria-selected', 'true')
  const row = page.getByRole('tabpanel').locator('tbody tr').filter({ hasText: '报销审批' })
  await expect(row).toContainText('未读')
  expect(backend.callsOf('crm.approval.list_tasks').some((c) => c.args.kind === 'cc')).toBe(true)
  // 待我审批页签中的委托代审标识
  await page.getByRole('tab', { name: '待我审批' }).click()
  await expect(page.locator('[data-zk="delegated-from"]').first()).toHaveText('代 张销售 审批（委托）')
})

test('移动端：审批链与退回 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('manager1')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/m/a/crm/approvals/${CLAIM}`)
  const flow = page.locator('[data-zk="approval-flow"]')
  await expect(flow.getByText('第 2 级 · 已完成')).toBeVisible()
  await expect(flow.getByText('或签：任一人同意即可 · 0/2 人已同意')).toBeVisible()
  await expect(flow.getByText('还没轮到')).toBeVisible()
  await expect(page.getByText('这条审批原本由 张销售 处理，因其委托由你代审')).toBeVisible()
  await page.locator('[data-action="return"]').click()
  await page.getByText('退回给发起人（张销售）修改后重新提交').click()
  await page.locator('[data-action="confirm-return"]').click()
  await expect.poll(() => backend.callsOf('crm.approval.return_to').at(-1)?.args.step).toBe('initiator')
})
