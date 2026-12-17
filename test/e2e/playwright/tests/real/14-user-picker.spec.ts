// 人员字段的选择（ADR-111，真实后端）：普通业务用户（没有任何平台角色）在表单的人员字段里能按姓名搜到同事并选中，
// 保存后详情页显示同事的姓名。回归：选择器原来调用只给管理员的 platform.user.list，普通用户搜不到人。
import { eventually, expect, Session, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''
const PASS = 'e2e-user-picker-password'

async function ensureUser(admin: Session, username: string, displayName: string): Promise<string> {
  const list = await admin.must('platform.user.list', { query: username })
  const found = (list.items as Array<{ id: string; username: string }>).find((u) => u.username === username)
  if (found) return found.id
  const u = await admin.confirmAndCall('platform.user.create', { username, displayName, password: PASS })
  return String(u.id)
}

test('普通用户在请假单的 "工作交接人" 中搜到并选中同事，详情显示姓名 @real', async ({ page, baseURL, loginAs }) => {
  test.setTimeout(300_000)
  const admin = await Session.login(baseURL ?? '', adminUser, adminPass)
  const stamp = Date.now().toString(36).slice(-5)
  const app = `upk${stamp}`
  const colleague = `交接同事${stamp}`
  try {
    await admin.confirmAndCall('platform.app.create', { key: app, name: `人员选择-${stamp}`, template: 'oa' })
    await eventually(`应用 ${app} 变为 active`, 120_000, async () => {
      return (await admin.call('platform.app.get', { key: app })).body.status === 'active'
    })
    const empName = `upkemp${stamp}`
    const empId = await ensureUser(admin, empName, `请假员工${stamp}`)
    await ensureUser(admin, `upkcol${stamp}`, colleague)
    await admin.confirmAndCall(`${app}.role.bind`, { role: 'employee', subjectType: 'user', subjectId: empId })

    const emp = await loginAs(empName, PASS)
    await eventually('员工获得角色', 60_000, async () => {
      return (await emp.call(`${app}.leave_request.query`, {})).status === 200
    })
    // 普通用户确实不能调用只给管理员的用户列表
    expect((await emp.call('platform.user.list', { query: colleague })).status).toBe(403)
    const created = await emp.must(`${app}.leave_request.create`, {
      leave_type: 'annual',
      start_date: '2027-01-04',
      end_date: '2027-01-05',
      days: '2',
      reason: '回老家',
    })

    await page.goto(`/a/${app}/objects/leave_request/${created.id}/edit`)
    const field = page.locator('[data-field="handover_to"]')
    await field.locator('.ant-select').click()
    await field.locator('input').fill(colleague)
    await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: colleague }).click()
    await page.locator('[data-action="submit"]').click()
    await expect(page).toHaveURL(new RegExp(`/objects/leave_request/${created.id}$`))
    // 详情页字段区显示同事姓名（页头摘要也可能显示，限定在字段区，ADR-138）
    await expect(page.locator('[data-zk="detail-fields"]').getByText(colleague)).toBeVisible()
    const rec = await emp.must(`${app}.leave_request.get`, { id: created.id })
    expect(rec.handover_to).toBeTruthy()
  } finally {
    await admin.dispose()
  }
})
