// 第 12.2 节 "角色与权限"、第 14.7 节第 3 步：/studio/:app/roles 的权限矩阵（角色 × 对象 × 查看 / 新建 / 编辑 / 删除 + 数据范围）
// 编辑草稿中的 Role：勾选即 draft.save，写回的 YAML 只改动涉及的条目；显示名而非程序名。
import { OPPORTUNITY_YAML } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SALES_ROLE = `apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: sales
  id: rol_sales
  title: 销售
spec:
  # 销售只能看自己负责的商机
  permissions:
    - objects: [opportunity]
      actions: [read, create]
      rows:
        - scope: owner
`

test('角色与权限：矩阵勾选与数据范围写回草稿 @mock', async ({ page, backend, crm, loginAs }) => {
  crm.draft = `${OPPORTUNITY_YAML.trimEnd()}\n---\n${SALES_ROLE}`
  backend.on('crm.role.list', () => ({
    roles: [{ name: 'sales', title: '销售', builtin: false, memberCount: 0 }],
  }))
  backend.on('crm.role.members', () => ({ role: { name: 'sales', title: '销售' }, members: [] }))
  await loginAs('admin')
  await page.goto('/studio/crm/roles')

  const matrix = page.locator('[data-zk="permission-matrix"]')
  await expect(matrix).toBeVisible()
  await expect(matrix.getByRole('cell', { name: '商机', exact: true })).toBeVisible()
  // 程序名不出现在矩阵中
  await expect(matrix).not.toContainText('opportunity')
  await expect(matrix.getByRole('checkbox', { name: '商机 查看' })).toBeChecked()
  await expect(matrix.getByRole('checkbox', { name: '商机 编辑' })).not.toBeChecked()

  // 勾选 "编辑" → draft.save：动作追加到原条目，注释保留
  const before = backend.callsOf('crm.dsl.draft.save').length
  await matrix.getByRole('checkbox', { name: '商机 编辑' }).click() // 受控：保存后才变为勾选
  await expect.poll(() => backend.callsOf('crm.dsl.draft.save').length).toBe(before + 1)
  const saved = String(backend.callsOf('crm.dsl.draft.save').at(-1)?.args.source)
  expect(saved).toContain('actions: [read, create, update]')
  expect(saved).toContain('# 销售只能看自己负责的商机')
  await expect(matrix.getByRole('checkbox', { name: '商机 编辑' })).toBeChecked()

  // 数据范围：本人负责的 → 本部门的
  await matrix.getByRole('combobox', { name: '商机 数据范围' }).click()
  await page.locator('.ant-select-dropdown').getByText('本部门的', { exact: true }).click()
  await expect.poll(() => backend.callsOf('crm.dsl.draft.save').length).toBe(before + 2)
  expect(String(backend.callsOf('crm.dsl.draft.save').at(-1)?.args.source)).toContain('scope: department')
})
