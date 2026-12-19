// 按部门授予的角色（ADR-071，第 12.2 节）：角色标注"按部门授予"，添加成员时必须选择负责的部门（可含下级），
// 同一人负责多个部门时分行显示；移除时带上部门。后端能力在 spec 内模拟。
import type { Args } from '../../mock/backend.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('按部门授予的角色：必须选部门，成员行显示负责的部门 @mock', async ({ page, backend, crm, loginAs }) => {
  const { sales1 } = crm.users
  const members: Array<Record<string, unknown>> = [
    {
      subjectType: 'user',
      subjectId: sales1.id,
      displayName: '张销售',
      includeSubDepartments: false,
      createdAt: '2026-12-01T00:00:00Z',
      scopeDepartmentId: 'dep_east',
      scopeDepartmentName: '华东销售部',
      scopeIncludeChildren: true,
    },
  ]
  backend.on('platform.org.tree', () => ({
    departments: [
      { id: 'dep_root', name: '总部', parentId: null, depth: 0, status: 'active', members: [] },
      { id: 'dep_east', name: '华东销售部', parentId: 'dep_root', depth: 1, status: 'active', members: [] },
      { id: 'dep_south', name: '华南销售部', parentId: 'dep_root', depth: 1, status: 'active', members: [] },
    ],
  }))
  backend.on('platform.org.search', (a: Args) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  backend.on('crm.role.list', () => ({
    roles: [
      { id: 'r1', name: 'dept_manager', title: '部门经理', builtin: false, memberCount: 1, scopedByDepartment: true },
    ],
  }))
  backend.on('crm.role.members', () => ({ role: { id: 'r1', name: 'dept_manager', title: '部门经理' }, members }))
  backend.on('crm.role.bind', (a: Args) => {
    members.push({
      subjectType: a.subjectType,
      subjectId: a.subjectId,
      displayName: '张销售',
      includeSubDepartments: false,
      createdAt: '2026-12-12T00:00:00Z',
      scopeDepartmentId: a.scopeDepartmentId,
      scopeDepartmentName: a.scopeDepartmentId === 'dep_south' ? '华南销售部' : String(a.scopeDepartmentId),
      scopeIncludeChildren: a.scopeIncludeChildren,
    })
    return {}
  })
  backend.on('crm.role.unbind', () => ({}))

  await loginAs('admin')
  await page.goto('/studio/crm/roles')
  await expect(page.getByText('按部门授予')).toBeVisible()
  // 没有默认业务角色时不预选（ADR-231）：先选中角色
  await page.locator('[data-role="dept_manager"]').getByRole('radio').check()
  await expect(page.locator('[data-zk="member-scope"]').first()).toHaveText('负责 华东销售部 及下级部门')

  await page.getByRole('button', { name: '添加成员' }).click()
  const dlg = page.getByRole('dialog', { name: '添加成员' })
  await expect(dlg.locator('[data-zk="role-scope"]')).toContainText('成员只管理所选部门的数据')
  await dlg.getByLabel('员工', { exact: true }).click()
  await dlg.getByLabel('员工', { exact: true }).fill('张销售')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '张销售' }).click()
  // 没选部门不能提交
  await expect(dlg.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })).toBeDisabled()
  await dlg.getByLabel('负责的部门').click()
  await page.locator('.ant-select-dropdown:visible').getByText('华南销售部').click()
  await dlg.locator('[data-zk="role-scope"] .ant-alert').click()
  await expect(page.locator('.ant-select-dropdown:visible')).toHaveCount(0)
  await dlg.getByRole('checkbox', { name: '含下级部门' }).uncheck()
  await dlg.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect.poll(() => backend.callsOf('crm.role.bind').length).toBe(1)
  expect(backend.callsOf('crm.role.bind')[0]?.args).toMatchObject({
    role: 'dept_manager',
    subjectType: 'user',
    subjectId: sales1.id,
    scopeDepartmentId: 'dep_south',
    scopeIncludeChildren: false,
  })
  await expect(page.locator('[data-zk="member-scope"]').filter({ hasText: '负责 华南销售部' })).toBeVisible()

  // 移除带上部门（同一人在华东的绑定不受影响）
  const row = page.locator('.ant-list-item').filter({ hasText: '华南销售部' })
  await (await rowMenuItem(page, row, '移除')).click()
  await page
    .getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })
    .last()
    .click()
  await expect.poll(() => backend.callsOf('crm.role.unbind').at(-1)?.args.scopeDepartmentId).toBe('dep_south')
})
