// 角色与成员（第 12.11.5 节，ADR-230、231、235、239）：员工误绑负责人的防线——默认不选中内置角色、
// 弹窗标题写明目标角色、授予内置角色有红色影响说明与人数且须勾选 "我了解"；业务管理员看不到内置角色的添加 / 移除；
// "按人查看" 解释角色来源并可直接添加；平台管理员 "接管应用" 与人员详情 "应用与角色"。
import { PermScenario } from '../../mock/perm.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const okButton = (dlg: import('@playwright/test').Locator) =>
  dlg.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ })

test('没有默认业务角色时不选中任何角色；选业务角色添加成员不出现高权限警示 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  new PermScenario(backend, crm, { defaultRole: false })
  await loginAs('admin')
  await page.goto('/studio/crm/roles')
  // 内置角色与业务角色分组，带等级标记与一句说明
  await expect(page.getByText('内置角色', { exact: true })).toBeVisible()
  await expect(page.getByText('业务角色', { exact: true })).toBeVisible()
  await expect(page.locator('[data-role="admin"] [data-zk="role-level"]')).toHaveText('最高权限')
  await expect(page.locator('[data-role="sales"]')).toContainText('可查看、新建、修改本人负责的商机')
  // 默认不选中（尤其不是负责人），提示先选角色，没有 "添加成员"
  await expect(page.locator('[data-zk="pick-role-first"]')).toContainText('先在左侧选择要添加成员的角色')
  await expect(page.locator('[data-action="role-add-member"]')).toHaveCount(0)

  await page.locator('[data-role="sales"]').getByRole('radio').check()
  await page.locator('[data-action="role-add-member"]').click()
  const dlg = page.getByRole('dialog', { name: '添加成员到「销售」' })
  await expect(dlg).toBeVisible()
  await expect(dlg.locator('[data-zk="role-impact"]')).toHaveCount(0)
  await dlg.getByLabel('员工', { exact: true }).click()
  await dlg.getByLabel('员工', { exact: true }).fill('李销售')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '李销售' }).click()
  await okButton(dlg).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect.poll(() => backend.callsOf('crm.role.bind').at(-1)?.args.role).toBe('sales')
  expect(backend.callsOf('crm.role.impact')).toHaveLength(0)
})

test('默认选中 DSL 默认业务角色 @mock', async ({ page, backend, crm, loginAs }) => {
  new PermScenario(backend, crm)
  await loginAs('admin')
  await page.goto('/studio/crm/roles')
  await expect(page.locator('[data-role="sales"]').getByRole('radio')).toBeChecked()
  await expect(page.locator('[data-role="admin"]').getByRole('radio')).not.toBeChecked()
  await expect(page.locator('[data-action="role-add-member"]')).toBeVisible()
})

test('授予负责人：红色影响说明、部门影响人数、勾选 "我了解" 后才能确定，按 ID 授予 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  new PermScenario(backend, crm)
  backend.on('platform.org.tree', () => ({
    departments: [
      { id: 'dep_root', name: '总部', parentId: null, depth: 0, status: 'active', members: [] },
      { id: 'dep_east', name: '华东销售部', parentId: 'dep_root', depth: 1, status: 'active', members: [] },
    ],
  }))
  await loginAs('admin')
  await page.goto('/studio/crm/roles')
  await page.locator('[data-role="admin"]').getByRole('radio').check()
  await page.locator('[data-action="role-add-member"]').click()
  const dlg = page.getByRole('dialog', { name: '添加成员到「应用负责人」' })
  const impact = dlg.locator('[data-zk="role-impact"]')
  await expect(impact).toBeVisible()
  await expect(impact).toHaveClass(/ant-alert-error/)
  // 选部门：服务端影响说明、约 N 人与警告
  // 下拉有展开动画：点到为止，直到部门选择框出现
  await expect(async () => {
    await dlg.getByLabel('类型').click()
    await page
      .locator('.ant-select-dropdown:visible .ant-select-item-option')
      .filter({ hasText: /^部门$/ })
      .click()
    await expect(dlg.getByRole('combobox', { name: '部门' })).toBeVisible({ timeout: 1000 })
  }).toPass()
  await dlg.getByRole('combobox', { name: '部门' }).click()
  await page.locator('.ant-select-dropdown:visible').getByText('华东销售部').click()
  await expect(impact).toContainText('授予 所选部门「应用负责人」：可修改应用结构、管理全部成员、查看和修改全部数据')
  await expect(impact.locator('[data-zk="role-impact-count"]')).toHaveText('将影响约 37 人')
  await expect(impact).toContainText('将来调入该部门的人也会自动获得')
  await expect(okButton(dlg)).toBeDisabled()
  await impact.getByRole('checkbox', { name: '我了解这会授予高权限' }).check()
  await expect(okButton(dlg)).toBeEnabled()
  await okButton(dlg).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect.poll(() => backend.callsOf('crm.role.bind').at(-1)?.status).toBe(200)
  expect(backend.callsOf('crm.role.bind').at(-1)?.args).toMatchObject({ role: 'rol_admin', subjectType: 'department' })
})

test('业务管理员：看不到内置角色的添加 / 移除，业务角色可以管理 @mock', async ({ page, backend, crm, loginAs }) => {
  const perm = new PermScenario(backend, crm)
  perm.access.set('manager1', 'biz_admin')
  await loginAs('manager1')
  await page.goto('/studio/crm/roles')
  await page.locator('[data-role="admin"]').getByRole('radio').check()
  await expect(page.getByText('管理员', { exact: true })).toBeVisible()
  await expect(page.locator('[data-action="role-add-member"]')).toHaveCount(0)
  await expect(page.getByText('内置角色的成员只能由应用负责人调整。')).toBeVisible()
  await expect(page.locator('.ant-list-item [data-action="row-more"]')).toHaveCount(0)
  await page.locator('[data-role="sales"]').getByRole('radio').check()
  await expect(page.locator('[data-action="role-add-member"]')).toBeVisible()
  // 角色定义（权限矩阵）是应用结构：业务管理员看不到，也不请求 DSL（第 8.3.1 节）
  expect(backend.callsOf('crm.dsl.get')).toEqual([])
  expect(backend.callsOf('crm.dsl.draft.get')).toEqual([])
})

test('按人查看：没有角色时说明原因，并可直接添加到默认业务角色 @mock', async ({ page, backend, crm, loginAs }) => {
  new PermScenario(backend, crm)
  await loginAs('admin')
  await page.goto('/studio/crm/roles')
  await page.getByRole('tab', { name: '按人查看' }).click()
  const pick = page.getByLabel('选择人员')
  await pick.click()
  await pick.fill('李销售')
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '李销售' }).click()
  const explain = page.locator('[data-zk="role-explain"]')
  await expect(explain).toContainText('他不在本应用的任何角色中')
  await explain.locator('[data-action="explain-add"]').click()
  const dlg = page.getByRole('dialog', { name: '添加成员到「销售」' })
  await expect(dlg).toContainText('李销售')
  await okButton(dlg).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect(explain).toContainText('销售')
  await expect(explain).toContainText('直接授予')
  expect(backend.callsOf('crm.role.bind').at(-1)?.args).toMatchObject({ role: 'sales', subjectId: crm.users.sales2.id })
})

test('平台管理：无负责人的应用标红，"接管应用" 默认自己、原因必填并走人工确认 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const perm = new PermScenario(backend, crm)
  perm.removeOwners()
  await loginAs('admin')
  await page.goto('/admin/apps')
  const row = page.getByRole('row').filter({ hasText: 'crm' })
  await expect(row.locator('[data-zk="owner-count"]')).toHaveText('无负责人')
  await (await rowMenuItem(page, row, '接管应用')).click()
  const dlg = page.getByRole('dialog', { name: /接管应用「/ })
  await expect(dlg.locator('[data-zk="takeover-dialog"]')).toContainText('管理员')
  await expect(dlg.locator('[data-action="takeover-ok"]')).toBeDisabled()
  await dlg.getByLabel('原因').fill('原负责人已离职，临时接管')
  await dlg.locator('[data-action="takeover-ok"]').click()
  // 确认卡出现有动画：点到确认卡关闭为止
  const confirmBtn = page.getByRole('button', { name: '确认执行' })
  await expect(async () => {
    await confirmBtn.click()
    await expect(confirmBtn).toBeHidden({ timeout: 1000 })
  }).toPass()
  await expect.poll(() => backend.callsOf('platform.app.assign_owner').at(-1)?.status).toBe(200)
  expect(backend.callsOf('platform.app.assign_owner').at(-1)?.args).toEqual({
    app: 'crm',
    userId: crm.users.admin.id,
    reason: '原负责人已离职，临时接管',
  })
  await expect(row.locator('[data-zk="owner-count"]')).toHaveText('1 人')
})

test('人员详情 "应用与角色"：列出各应用的角色与来源 @mock', async ({ page, backend, crm, loginAs }) => {
  const perm = new PermScenario(backend, crm)
  const { sales1 } = crm.users
  perm.bindings.push({ role: 'sales', subjectType: 'user', subjectId: sales1.id, displayName: sales1.displayName })
  backend.on('platform.user.list', () => ({
    items: [
      {
        id: sales1.id,
        username: sales1.username,
        displayName: sales1.displayName,
        status: 'active',
        managerId: null,
        isService: false,
        departments: [],
        positions: [],
        level: 0,
      },
    ],
  }))
  await loginAs('admin')
  await page.goto('/admin/users')
  await (await rowMenuItem(page, page.getByRole('row').filter({ hasText: sales1.displayName }), '应用与角色')).click()
  const access = page.locator('[data-zk="user-app-access"]')
  await expect(access).toContainText('销售')
  await expect(access).toContainText('直接授予')
})
