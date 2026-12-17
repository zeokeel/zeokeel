// 组织：岗位与职级（platform.position.*）、用户的岗位与汇报线（platform.user.set_positions）、
// 部门分管领导（platform.department.update supervisorId）、停用员工后引导离职交接（ADR-070、076；第 12 章）。
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Pos = { id: string; code: string; name: string; level: number; status: string; holderCount: number }

function installOrg(backend: MockBackend, crm: CrmScenario) {
  const positions: Pos[] = [
    { id: 'p-mgr', code: 'DEPT_MGR', name: '部门经理', level: 5, status: 'active', holderCount: 1 },
    { id: 'p-sales', code: 'SALES', name: '销售专员', level: 3, status: 'active', holderCount: 2 },
  ]
  const { manager, sales1 } = crm.users
  const userView = (u: typeof sales1, extra: Record<string, unknown> = {}) => ({
    id: u.id,
    username: u.username,
    displayName: u.displayName,
    email: null,
    phone: null,
    status: 'active',
    locale: 'zh-CN',
    timezone: 'Asia/Shanghai',
    managerId: u.managerId ?? null,
    isService: false,
    departments: [{ id: 'dep_root', name: '总部', isPrimary: true }],
    createdAt: '',
    updatedAt: '',
    lastLoginAt: null,
    ...extra,
  })
  const salesPositions = [{ positionId: 'p-sales', code: 'SALES', name: '销售专员', level: 3, isPrimary: true }]
  backend.on('platform.position.list', (a) => ({
    items: positions.filter((p) => a.includeArchived || p.status === 'active'),
  }))
  backend.on('platform.position.create', (a) => {
    const p = {
      id: `p-${a.code}`,
      code: String(a.code),
      name: String(a.name),
      level: Number(a.level),
      status: 'active',
      holderCount: 0,
    }
    positions.push(p)
    return p
  })
  backend.on('platform.position.update', (a) => Object.assign(positions.find((p) => p.id === a.id) ?? {}, a))
  backend.on('platform.position.archive', (a) => {
    const p = positions.find((x) => x.id === a.id)
    if (p) p.status = 'archived'
    return {}
  })
  backend.on('platform.user.list', () => ({
    items: [userView(manager), userView(sales1, { positions: salesPositions, level: 3 })],
  }))
  backend.on('platform.user.get', (a) => {
    const u = backend.userById(String(a.id))
    return u ? userView(u) : {}
  })
  backend.on('platform.user.update', () => ({}))
  backend.on('platform.user.set_positions', () => ({ level: 5 }))
  backend.on('platform.user.disable', () => ({ handoverSuggested: true }))
  backend.on('platform.org.search', (a) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  return positions
}

test('岗位与职级：新建岗位后按职级列出 @mock', async ({ page, backend, crm, loginAs }) => {
  installOrg(backend, crm)
  await loginAs('admin')
  await page.goto('/admin/positions')
  await expect(page.getByRole('heading', { name: '岗位与职级' })).toBeVisible()
  await expect(page.getByRole('row').filter({ hasText: '部门经理' })).toContainText('5 级')
  await page.getByRole('button', { name: '新建岗位' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('岗位名称').fill('财务总监')
  await dialog.getByLabel('岗位编码').fill('CFO')
  await dialog.getByLabel('职级').fill('7')
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect(page.getByRole('row').filter({ hasText: '财务总监' })).toContainText('7 级')
  expect(backend.callsOf('platform.position.create')[0]?.args).toMatchObject({
    code: 'CFO',
    name: '财务总监',
    level: 7,
  })
  // 职级高的排在前面
  const names = await page.getByRole('row').allInnerTexts()
  expect(names.findIndex((r) => r.includes('财务总监'))).toBeLessThan(names.findIndex((r) => r.includes('部门经理')))
})

test('用户：分配主岗位，查看汇报线；停用后引导离职交接 @mock', async ({ page, backend, crm, loginAs }) => {
  installOrg(backend, crm)
  await loginAs('admin')
  await page.goto('/admin/users')
  const row = page.getByRole('row').filter({ hasText: '张销售' })
  await expect(row).toContainText('销售专员')
  await expect(row).toContainText('3 级')
  await row.getByRole('button', { name: '编辑' }).click()
  const dialog = page.getByRole('dialog')
  // 汇报线：直属上级逐级向上
  await expect(dialog.locator('[data-zk="reporting-line"]')).toContainText('王经理')
  await dialog.getByRole('button', { name: '添加岗位' }).click()
  await dialog.getByLabel('岗位', { exact: true }).last().click()
  await page
    .locator('.ant-select-dropdown:visible .ant-select-item-option')
    .filter({ hasText: /部门经理/ })
    .click()
  await dialog.getByRole('radio', { name: '主岗位' }).last().check()
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect.poll(() => backend.callsOf('platform.user.set_positions').length).toBe(1)
  expect(backend.callsOf('platform.user.set_positions')[0]?.args).toMatchObject({
    userId: crm.users.sales1.id,
    positions: [
      { positionId: 'p-sales', isPrimary: false },
      { positionId: 'p-mgr', isPrimary: true },
    ],
  })
  // 停用 → 提示交接 → 跳到交接页并带上该员工
  await (await rowMenuItem(page, row, '停用')).click()
  await page.getByRole('button', { name: /确\s*定|OK/ }).click()
  await expect(page.getByText('张销售 名下可能还有负责的记录和待办审批')).toBeVisible()
  await page.getByRole('button', { name: '去交接' }).click()
  await expect(page).toHaveURL(new RegExp(`/admin/handover\\?from=${crm.users.sales1.id}`))
})

test('部门：设置分管领导 @mock', async ({ page, backend, crm, loginAs }) => {
  installOrg(backend, crm)
  const dept = {
    id: 'dep_sales',
    parentId: null,
    name: '销售部',
    code: 'S',
    leaderId: crm.users.manager.id,
    sort: 0,
    status: 'active',
    depth: 0,
  }
  backend.on('platform.org.tree', (a) => ({
    departments: [
      {
        ...dept,
        ...(a.includeMembers
          ? {
              members: Object.values(crm.users).map((u) => ({ id: u.id, displayName: u.displayName, isPrimary: true })),
            }
          : {}),
      },
    ],
  }))
  backend.on('platform.department.update', (a) => Object.assign(dept, a))
  await loginAs('admin')
  await page.goto('/admin/departments')
  const row = page.getByRole('row').filter({ hasText: '销售部' })
  await expect(row).toContainText('王经理')
  await row.getByRole('button', { name: '编辑' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('分管该部门的上级领导')).toBeVisible()
  await dialog.getByLabel('分管领导').click()
  await dialog.getByLabel('分管领导').fill('管理员')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '管理员' }).click()
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect.poll(() => backend.callsOf('platform.department.update')[0]?.args.supervisorId).toBe(crm.users.admin.id)
  await expect(row).toContainText('管理员')
})
