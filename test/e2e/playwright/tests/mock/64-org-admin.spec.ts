// 组织内多公司与分级管理员（ADR-095、ADR-096，第 9.10 节）：平台管理员把部门标记为公司、授予分级管理员并选择管理范围；
// 分级管理员只看到人员、部门等组织管理入口，部门页只对范围内的部门显示操作。后端能力在 spec 内模拟。
import type { Args, MockBackend, MockUser } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Dept = { id: string; name: string; parentId: string | null; depth: number; status: string; isCompany: boolean }

const isAdmin = (u: MockUser) => u.role === 'admin'

// 集团 ⊃ A 公司 ⊃ A1 公司 ⊃ A1 销售部；集团 ⊃ B 公司
function installOrg(backend: MockBackend, crm: CrmScenario, orgAdmin?: MockUser) {
  const depts: Dept[] = [
    { id: 'dep_g', name: '集团总部', parentId: null, depth: 0, status: 'active', isCompany: false },
    { id: 'dep_a', name: 'A 公司', parentId: 'dep_g', depth: 1, status: 'active', isCompany: true },
    { id: 'dep_a1', name: 'A1 公司', parentId: 'dep_a', depth: 2, status: 'active', isCompany: false },
    { id: 'dep_a1s', name: 'A1 销售部', parentId: 'dep_a1', depth: 3, status: 'active', isCompany: false },
    { id: 'dep_b', name: 'B 公司', parentId: 'dep_g', depth: 1, status: 'active', isCompany: true },
  ]
  backend.on('platform.org.tree', () => ({ departments: depts.map((d) => ({ ...d, members: [] })) }))
  backend.on('platform.org.search', (a: Args) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  backend.on('platform.company.list', () => ({
    items: depts.filter((d) => d.isCompany).map((d) => ({ id: d.id, name: d.name, parentCompanyId: null })),
  }))
  backend.on('platform.company.set', {
    allowed: isAdmin,
    handler: (a: Args) => {
      const d = depts.find((x) => x.id === a.departmentId)
      if (d) d.isCompany = a.isCompany === true
      return { id: a.departmentId, isCompany: a.isCompany }
    },
  })
  backend.on('platform.idp.list', { allowed: isAdmin, handler: () => ({ items: [] }) })
  backend.on('platform.department.create', () => ({ id: 'dep_new' }))
  backend.on('platform.department.update', () => ({}))
  backend.on('platform.user.list', () => ({ items: [] }))
  backend.on('platform.group.create', () => ({}))
  backend.on('platform.group.list', () => ({ items: [] }))
  if (orgAdmin) {
    backend.on('platform.user.me', (_a, ctx) => ({
      id: ctx.user.id,
      username: ctx.user.username,
      displayName: ctx.user.displayName,
      platformRoles: ctx.user.id === orgAdmin.id ? ['org_admin'] : isAdmin(ctx.user) ? ['platform_admin'] : [],
      ...(ctx.user.id === orgAdmin.id ? { adminScope: [{ id: 'dep_a', name: 'A 公司' }] } : {}),
    }))
  }
  return depts
}

test('公司：平台管理员把部门标记为公司 @mock', async ({ page, backend, crm, loginAs }) => {
  installOrg(backend, crm)
  await loginAs('admin')
  await page.goto('/admin/companies')
  await expect(page.getByRole('heading', { name: '公司' })).toBeVisible()
  const row = page.locator('tr[data-row-key="dep_a1s"]')
  await expect(row).toContainText('A 公司') // 所属公司：最近的公司祖先
  await page.getByRole('switch', { name: 'A1 公司 是公司' }).click()
  await expect.poll(() => backend.callsOf('platform.company.set').length).toBe(1)
  expect(backend.callsOf('platform.company.set')[0]?.args).toMatchObject({ departmentId: 'dep_a1', isCompany: true })
  await expect(row).toContainText('A1 公司')
  // 部门页显示公司标记
  await page.goto('/admin/departments')
  await expect(page.locator('tr[data-row-key="dep_b"]').getByText('公司', { exact: true })).toBeVisible()
})

test('分级管理员：授予时必须选择管理范围 @mock', async ({ page, backend, crm, loginAs }) => {
  installOrg(backend, crm)
  const { manager } = crm.users
  const members: Array<Record<string, unknown>> = []
  backend.on('platform.role.list', () => ({
    roles: [
      { role: 'platform_admin', title: '平台管理员', members: [] },
      { role: 'org_admin', title: '分级管理员', members },
    ],
  }))
  backend.on('platform.role.bind', (a: Args) => {
    members.push({ ...a, displayName: '王经理', scopeDepartmentName: 'A 公司' })
    return {}
  })
  backend.on('platform.role.unbind', () => ({}))
  await loginAs('admin')
  await page.goto('/admin/roles')
  const card = page.locator('.ant-card').filter({ hasText: '分级管理员' })
  await card.getByRole('button', { name: '添加成员' }).click()
  const dlg = page.getByRole('dialog', { name: '添加成员' })
  // 负载高时下拉动画中的点击可能落空：直到选中项显示王经理为止
  await expect(async () => {
    await dlg.getByLabel('员工', { exact: true }).click()
    await dlg.getByLabel('员工', { exact: true }).fill('王经理')
    await page
      .locator('.ant-select-dropdown:visible .ant-select-item-option')
      .filter({ hasText: '王经理' })
      .click({ timeout: 3000 })
    await expect(dlg.getByTitle('王经理')).toBeVisible({ timeout: 1000 })
  }).toPass({ timeout: 15000 })
  await expect(dlg.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })).toBeDisabled()
  await dlg.getByLabel('管理范围').click()
  await page.locator('.ant-select-dropdown:visible').getByText('A 公司', { exact: true }).click()
  await dlg.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect.poll(() => backend.callsOf('platform.role.bind').length).toBe(1)
  expect(backend.callsOf('platform.role.bind')[0]?.args).toMatchObject({
    role: 'org_admin',
    subjectType: 'user',
    subjectId: manager.id,
    scopeDepartmentId: 'dep_a',
  })
  await expect(card.getByText('管理：A 公司')).toBeVisible()
  await (await rowMenuItem(page, card.locator('.ant-list-item').filter({ hasText: '管理：A 公司' }), '移除')).click()
  await page
    .getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })
    .last()
    .click()
  await expect.poll(() => backend.callsOf('platform.role.unbind').at(-1)?.args.scopeDepartmentId).toBe('dep_a')
})

test('分级管理员：只看到组织管理入口，只能操作范围内的部门 @mock', async ({ page, backend, crm, loginAs }) => {
  const { manager } = crm.users
  installOrg(backend, crm, manager)
  await loginAs(manager.username)
  await page.goto('/admin/departments')
  await expect(page.locator('[data-zk="admin-scope-banner"]')).toContainText('A 公司')
  // 导航：组织管理可见；公司设置、登录方式不可见
  await expect(page.locator('a[href="/admin/users"]').first()).toBeVisible()
  await expect(page.locator('a[href="/admin/companies"]')).toHaveCount(0)
  await expect(page.locator('a[href="/admin/login-methods"]')).toHaveCount(0)
  // 不能新建根部门
  await expect(page.locator('[data-zk="page-header"]').getByRole('button', { name: '新建部门' })).toHaveCount(0)
  const ids: Record<string, string> = { 集团总部: 'dep_g', 'A 公司': 'dep_a', 'A1 公司': 'dep_a1', 'B 公司': 'dep_b' }
  const rowOf = (name: string) => page.locator(`tr[data-row-key="${ids[name]}"]`)
  // 范围根：只能新建下级
  await expect(rowOf('A 公司').getByRole('button', { name: '新建下级' })).toBeVisible()
  await expect(rowOf('A 公司').getByRole('button', { name: '编辑' })).toHaveCount(0)
  // 范围内的下级：可以编辑（编辑外露，新建下级、移动、归档在 "更多" 菜单中）
  await expect(rowOf('A1 公司').getByRole('button', { name: '编辑' })).toBeVisible()
  // 范围外：没有任何操作
  await expect(rowOf('B 公司').getByRole('button')).toHaveCount(0)
  await expect(rowOf('集团总部').getByRole('button', { name: '新建下级' })).toHaveCount(0)

  await rowOf('A1 公司').getByRole('button', { name: '编辑' }).click()
  const dlg = page.getByRole('dialog')
  await dlg.getByLabel('名称').fill('A1 子公司')
  await dlg.getByRole('button', { name: '保存' }).click()
  await expect.poll(() => backend.callsOf('platform.department.update')[0]?.args.id).toBe('dep_a1')
})

test('应用设置：平台管理员选择应用所属公司 @mock', async ({ page, backend, crm, loginAs }) => {
  installOrg(backend, crm)
  await loginAs('admin')
  await page.goto('/studio/crm/settings')
  await page.locator('[data-zk="app-settings-more"] summary').click()
  const card = page.locator('.ant-card').filter({ hasText: '所属公司' }).last()
  await expect(card).toBeVisible()
  await card.getByTestId('app-company-select').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option[title="B 公司"]').click()
  await expect.poll(() => backend.callsOf('platform.app.set_company').length).toBe(1)
  expect(backend.callsOf('platform.app.set_company')[0]?.args).toMatchObject({ key: 'crm', companyId: 'dep_b' })
  await expect(card).toContainText('B 公司')
})
