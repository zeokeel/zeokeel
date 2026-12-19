// 离职交接（platform.user.handover / platform.handover.*，ADR-076）：选择接收人与交接内容 → 预览将转移的内容
// （按应用、合计、需手工调整的流程）→ 开始交接 → 进度 → 结果（已完成 / 失败 / 需人工处理分开显示）。
import type { Args } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('离职交接：预览、开始、进度与结果 @mock', async ({ page, backend, crm, loginAs }) => {
  const { sales1, sales2 } = crm.users
  const user = (u: typeof sales1, status = 'active') => ({
    id: u.id,
    username: u.username,
    displayName: u.displayName,
    status,
    managerId: null,
    isService: false,
    departments: [],
  })
  backend.on('platform.user.get', (a: Args) => (a.id === sales1.id ? user(sales1, 'disabled') : user(sales2)))
  backend.on('platform.user.list', () => ({ items: [user(sales1, 'disabled'), user(sales2)] }))
  backend.on('platform.org.search', (a: Args) => ({
    users: [sales2]
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  const apps = [
    { app: 'crm', title: '客户管理', records: 128, tasks: 3, shares: 2, staticRefs: [] as string[] },
    {
      app: 'exp',
      title: '费用报销',
      records: 7,
      tasks: 1,
      shares: 0,
      staticRefs: ['审批 “报销审批” 第 2 步直接指定了该员工'],
    },
  ]
  let polls = 0
  // 交接任务已失败（队列不再自动重试）：页面用 platform.job.retry 重试原任务
  let retried = false
  backend.on('platform.job.get', (a: Args) => ({
    id: a.id,
    queue: 'maintenance',
    kind: 'platform.handover',
    status: retried ? 'succeeded' : 'failed',
    createdAt: new Date().toISOString(),
  }))
  backend.on('platform.job.retry', (a: Args) => {
    retried = true
    return { id: a.id, status: 'queued' }
  })
  const history: Array<Record<string, unknown>> = []
  backend.on('platform.handover.preview', () => ({ apps }))
  backend.on('platform.user.handover', (a: Args) => {
    history.push({
      id: 'h1',
      fromUser: a.userId,
      toUser: a.toUserId,
      scope: a.scope,
      status: 'running',
      createdAt: new Date().toISOString(),
    })
    return { id: 'h1', jobId: 'j1' }
  })
  backend.on('platform.handover.get', () => {
    polls++
    const base = history[0] ?? {}
    if (polls < 2) return { ...base, status: 'running', report: null }
    return {
      ...base,
      status: retried ? 'succeeded' : 'failed',
      jobId: 'j1',
      finishedAt: new Date().toISOString(),
      report: {
        apps: [
          {
            ...apps[0],
            status: 'succeeded',
            records: { moved: 128, total: 128 },
            skippedTasks: ['合同审批 HT-12：李销售是发起人，不能审批自己的申请'],
          },
          { ...apps[1], status: 'failed', records: { moved: 2, total: 7 }, error: '记录正在审批中，稍后重试' },
        ],
      },
    }
  })
  backend.on('platform.handover.list', () => ({ items: history }))

  await loginAs('admin')
  await page.goto(`/admin/handover?from=${sales1.id}`)
  await expect(page.getByRole('heading', { name: '离职交接' })).toBeVisible()
  await expect(page.getByText('还没有交接记录')).toBeVisible()
  // 离职员工已预填
  await expect(page.locator('[data-zk="admin-page"]')).toContainText('张销售')
  // 预览前不能开始交接
  await expect(page.getByRole('button', { name: '开始交接' })).toBeDisabled()
  await page.getByRole('combobox', { name: '接收人' }).click()
  await page.getByRole('combobox', { name: '接收人' }).fill('李销售')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '李销售' }).click()
  await page.getByRole('button', { name: '预览将转移的内容' }).click()
  const preview = page.locator('[data-zk="handover-preview"]')
  await expect(preview).toContainText('将转移给 李销售 的内容')
  await expect(preview).toContainText('合计：记录 135 条、待办 4 个、分享 2 个')
  await expect(preview).toContainText('写死了 张销售')
  await expect(preview).toContainText('审批 “报销审批” 第 2 步直接指定了该员工')
  expect(backend.callsOf('platform.handover.preview')[0]?.args).toEqual({ userId: sales1.id })
  // 改动交接内容后需要重新预览
  await page.getByRole('checkbox', { name: /记录分享/ }).uncheck()
  await expect(page.getByText('交接内容有变化，请重新预览')).toBeVisible()
  await expect(page.getByRole('button', { name: '开始交接' })).toBeDisabled()
  await page.getByRole('checkbox', { name: /记录分享/ }).check()

  await page.getByRole('button', { name: '开始交接' }).click()
  await page.locator('.ant-popconfirm').getByRole('button', { name: '开始交接' }).click()
  expect(backend.callsOf('platform.user.handover')[0]?.args).toMatchObject({
    userId: sales1.id,
    toUserId: sales2.id,
    scope: { owner: true, tasks: true, shares: true, roleBindings: false },
  })
  expect(backend.callsOf('platform.user.handover')[0]?.args).not.toHaveProperty('preview')
  await expect(page).toHaveURL(/\/admin\/handover\?id=h1/)
  const report = page.locator('[data-zk="handover-report"]')
  await expect(report).toContainText('张销售 → 李销售')
  await expect(report).toContainText('交接中')
  // 轮询到结果：成功、失败、需人工处理分开显示
  await expect(report).toContainText('部分应用交接失败', { timeout: 15_000 })
  await expect(report.locator('[data-zk="handover-failed"]')).toContainText('记录正在审批中，稍后重试')
  await expect(report.locator('[data-zk="handover-failed"]')).toContainText('记录 2/7 条')
  await expect(report.locator('[data-zk="handover-succeeded"]')).toContainText('客户管理')
  await expect(report.locator('[data-zk="handover-manual"]')).toContainText('审批 “报销审批” 第 2 步直接指定了该员工')
  await expect(report.locator('[data-zk="handover-manual"]')).toContainText('李销售是发起人，不能审批自己的申请')
  // 重试原任务（不是重新发起新的交接），之后显示完成
  await report.getByRole('button', { name: '重试' }).click()
  await expect.poll(() => backend.callsOf('platform.job.retry')[0]?.args?.id).toBe('j1')
  expect(backend.callsOf('platform.user.handover')).toHaveLength(1)
  await expect(report).toContainText('交接完成', { timeout: 15_000 })
  await page.getByRole('button', { name: '返回交接记录' }).click()
  await expect(page.getByRole('row').filter({ hasText: '张销售' })).toContainText('李销售')
})
