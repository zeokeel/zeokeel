// 构建工作室 "运行记录"（ADR-124）、设置页的集成子页链接（ADR-121）与平台管理 "发送公告"（ADR-123）。
import type { Args } from '../../mock/backend.ts'
import { flowInstance } from '../../mock/gapnav.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('运行记录：列表、筛选、详情步骤与取消运行中的流程 @mock', async ({ page, backend, loginAs }) => {
  const admin = (u: { role: string }) => u.role === 'admin'
  const runs = [
    flowInstance('run-1', 'notify_won', 'running', 'send_mail', { input: { id: 'opp-1' } }),
    flowInstance('run-2', 'notify_won', 'faulted', 'call_erp', {
      error: { code: 'unavailable', message: 'ERP 暂时不可用' },
    }),
    flowInstance('run-3', 'daily_digest', 'completed', 'end'),
  ]
  backend.on('crm.flow.list', {
    allowed: admin,
    handler: (a: Args) => ({
      items: runs.filter((r) => (!a.status || r.status === a.status) && (!a.workflow || r.workflow === a.workflow)),
    }),
  })
  backend.on('crm.flow.get', {
    allowed: admin,
    handler: (a: Args) => ({
      instance: runs.find((r) => r.id === a.id),
      steps: [
        { seq: 1, position: 'start', status: 'completed', startedAt: '2026-12-10T08:00:00Z' },
        { seq: 2, position: 'send_mail', status: 'running', startedAt: '2026-12-10T08:01:00Z' },
      ],
    }),
  })
  backend.on('crm.flow.cancel', {
    allowed: admin,
    handler: (a: Args) => {
      const r = runs.find((x) => x.id === a.id)
      if (r) r.status = 'cancelled'
      return { id: a.id, status: 'cancelled' }
    },
  })
  await loginAs('admin')
  // 从流程设计器进入
  await page.goto('/studio/crm/flows')
  await page.locator('[data-action="flow-runs"]').click()
  await expect(page).toHaveURL(/\/studio\/crm\/runs$/)
  const rows = page.locator('[data-page="studio-runs"] .ant-table-tbody tr.ant-table-row')
  await expect(rows).toHaveCount(3)
  await expect(rows.nth(1)).toContainText('出错')

  // 按状态筛选，写入地址参数
  // 只在下拉弹层展开动画结束后点选项（高负载下动画中的点击曾落空，弹层保持展开、地址未变）
  const option = (text: string) =>
    page
      .locator('.ant-select-dropdown:visible:not([class*="-appear"]):not([class*="-enter"]) .ant-select-item-option')
      .filter({ hasText: text })
  await page.getByRole('combobox', { name: '状态' }).click()
  await option('出错').click()
  await expect(page).toHaveURL(/status=faulted/)
  await expect(rows).toHaveCount(1)
  expect(backend.callsOf('crm.flow.list').at(-1)?.args).toMatchObject({ status: 'faulted' })
  await page.getByRole('combobox', { name: '状态' }).click()
  await option('全部状态').click()
  await expect(rows).toHaveCount(3)

  // 详情：步骤记录
  await rows.nth(0).getByRole('button', { name: '详情' }).click()
  await expect(page).toHaveURL(/run=run-1/)
  const drawer = page.locator('.ant-drawer')
  await expect(drawer).toContainText('运行详情')
  await expect(drawer).toContainText('send_mail')
  await expect(drawer).toContainText('opp-1')

  // 取消（危险操作：对话框 + 红色确认按钮，ADR-480）
  await drawer.locator('[data-action="cancel-run-detail"]').click()
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect.poll(() => backend.executed('crm.flow.cancel')).toBe(1)
  expect(backend.callsOf('crm.flow.cancel')[0]?.args).toMatchObject({ id: 'run-1' })
  await expect(drawer).toContainText('已取消')
})

test('运行记录：出错原因显示业务提示；没有流程能力时不显示入口 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.flow.list', () => ({
    items: [flowInstance('run-9', 'sync', 'faulted', 'call_erp', { error: { message: 'ERP 暂时不可用' } })],
  }))
  backend.on('crm.flow.get', () => ({
    instance: flowInstance('run-9', 'sync', 'faulted', 'call_erp', { error: { message: 'ERP 暂时不可用' } }),
    steps: [{ seq: 1, position: 'call_erp', status: 'faulted', startedAt: '2026-12-10T08:00:00Z' }],
  }))
  await loginAs('admin')
  await page.goto('/studio/crm/runs?run=run-9')
  await expect(page.locator('.ant-drawer')).toContainText('ERP 暂时不可用')
  await expect(page.locator('[data-action="cancel-run-detail"]')).toHaveCount(0)

  backend.caps.delete('crm.flow.list')
  await page.goto('/studio/crm/flows')
  await expect(page.locator('[data-zk="studio-flows"], [data-page]').first()).toBeVisible()
  await expect(page.locator('[data-action="flow-runs"]')).toHaveCount(0)
})

test('工作室设置：集成与访问卡片按能力链接密钥、入站接口、BI 访问 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.secret.list', () => ({ items: [] }))
  backend.on('crm.inbound.list', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/studio/crm/settings')
  await page.locator('[data-zk="app-settings-more"] summary').click()
  const card = page.locator('[data-zk="settings-subpages"]')
  await expect(card).toContainText('集成与访问')
  await expect(card.locator('[data-action="settings-secrets"]')).toHaveAttribute('href', '/studio/crm/settings/secrets')
  await expect(card.locator('[data-action="settings-bi"]')).toHaveCount(0)
  await card.locator('[data-action="settings-inbound"]').click()
  await expect(page).toHaveURL(/\/studio\/crm\/settings\/inbound$/)
})

test('发送公告：全体员工与指定部门，发送前二次确认 @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.notification.send', {
    allowed: (u) => u.role === 'admin',
    handler: (a: Args) => ({ sent: a.toAll ? 4 : 2 }),
  })
  backend.on('platform.org.tree', () => ({
    departments: [
      { id: 'dep_root', name: '总部', parentId: null, depth: 0, status: 'active', members: [] },
      { id: 'dep_sales', name: '销售部', parentId: 'dep_root', depth: 1, status: 'active', members: [] },
    ],
  }))
  await loginAs('admin')
  await page.goto('/admin')
  // 入口页的卡片（侧栏平铺后同名入口也在侧栏，ADR-490）
  await page.locator('main').getByRole('link', { name: '发送公告' }).click()
  await expect(page).toHaveURL(/\/admin\/announce$/)

  const form = page.locator('[data-zk="announce-form"]')
  await page.locator('[data-action="announce-send"]').click()
  await expect(page.getByText('请填写标题')).toBeVisible()
  await form.getByLabel('标题').fill('本周六 22:00 系统维护')
  await form.getByLabel('正文（可选）').fill('维护期间暂停使用')
  await page.locator('[data-action="announce-send"]').click()
  const confirm = page.getByRole('dialog', { name: '发送公告' })
  await expect(confirm).toContainText('确定向全体员工发送这条公告？')
  expect(backend.callsOf('platform.notification.send')).toHaveLength(0)
  await confirm.getByRole('button', { name: '发送' }).click()
  await expect(page.getByText('已发送给 4 人')).toBeVisible()
  expect(backend.callsOf('platform.notification.send')[0]?.args).toMatchObject({
    toAll: true,
    title: '本周六 22:00 系统维护',
    body: '维护期间暂停使用',
  })

  // 指定部门（含下级部门）
  await form.getByText('指定部门', { exact: true }).click()
  await form.getByLabel('标题').fill('部门通知')
  await page.locator('[data-action="announce-send"]').click()
  await expect(page.getByText('请选择发送对象')).toBeVisible()
  await form.getByRole('combobox', { name: '部门' }).click()
  await page.locator('.ant-select-tree-node-content-wrapper').filter({ hasText: '总部' }).click()
  await expect(form.locator('.ant-select-selection-item').filter({ hasText: '总部' })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.locator('[data-action="announce-send"]').click()
  await expect(confirm).toContainText('所选部门')
  await confirm.getByRole('button', { name: '发送' }).click()
  await expect.poll(() => backend.executed('platform.notification.send')).toBe(2)
  const args = backend.callsOf('platform.notification.send')[1]?.args ?? {}
  expect(args.toDepartments).toEqual(['dep_root'])
  expect(args.toAll).toBeUndefined()
})

test('非平台管理员看不到发送公告 @mock', async ({ page, loginAs }) => {
  await loginAs('sales1')
  await page.goto('/admin/announce')
  await expect(page.locator('[data-zk="announce-form"]')).toHaveCount(0)
})
