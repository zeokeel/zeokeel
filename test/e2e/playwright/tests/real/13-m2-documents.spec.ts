// 主从单据（ADR-060～066，真实后端）：采购模板中请购人在界面的明细子表录入两行明细并保存（组成创建、
// 明细权限由单据派生）→ 提交审批 → 部门经理同意 → 采购员在详情页用 "生成采购订单" 对话框部分转换 →
// 已转数量回写，再次打开对话框只列出剩余数量。过账、超量拒绝、冲销与预算的 API 级主流程见 test/e2e/v2_m2_documents_test.go。
import { eventually, expect, Session, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''
const PASS = 'e2e-m2-documents-password'

async function ensureUser(admin: Session, username: string): Promise<string> {
  const list = await admin.must('platform.user.list', { query: username })
  const found = (list.items as Array<{ id: string; username: string }>).find((u) => u.username === username)
  if (found) return found.id
  const u = await admin.confirmAndCall('platform.user.create', { username, displayName: username, password: PASS })
  return String(u.id)
}

test('请购明细在子表中录入 → 审批 → 详情页部分转换为采购订单，已转数量回写 @real', async ({
  page,
  baseURL,
  loginAs,
}) => {
  test.setTimeout(600_000)
  const admin = await Session.login(baseURL ?? '', adminUser, adminPass)
  const stamp = Date.now().toString(36).slice(-5)
  const app = `m2p${stamp}`
  try {
    await admin.confirmAndCall('platform.app.create', { key: app, name: `主从单据-${stamp}`, template: 'purchase' })
    await eventually(`应用 ${app} 变为 active`, 120_000, async () => {
      return (await admin.call('platform.app.get', { key: app })).body.status === 'active'
    })
    // 请购人在部门经理 boss 的部门中：采购审批第一步（部门经理）由 boss 处理；合计 ≤ 2 万不经财务
    const reqName = `m2req${stamp}`
    const bossName = `m2boss${stamp}`
    const reqId = await ensureUser(admin, reqName)
    const bossId = await ensureUser(admin, bossName)
    const dept = await admin.confirmAndCall('platform.department.create', {
      name: `采购测试部${stamp}`,
      leaderId: bossId,
    })
    await admin.confirmAndCall('platform.user.update', { id: reqId, departments: [{ id: dept.id, title: '员工' }] })
    await admin.confirmAndCall(`${app}.role.bind`, { role: 'requester', subjectType: 'user', subjectId: reqId })
    await admin.confirmAndCall(`${app}.role.bind`, { role: 'dept_manager', subjectType: 'user', subjectId: bossId })

    // ① 请购人：新建采购申请，在明细子表中录入两行
    const requester = await loginAs(reqName, PASS)
    await eventually('请购人获得角色', 60_000, async () => {
      return (await requester.call(`${app}.purchase_request.query`, {})).status === 200
    })
    await page.goto(`/a/${app}/objects/purchase_request/new`)
    await page.locator('[data-field="title"] input').fill('研发部笔记本电脑')
    await page.locator('[data-field="category"] .ant-select').click()
    await page.locator('.ant-select-dropdown:visible .ant-select-item-option').first().click()
    const lines = page.locator('[data-field="lines"]')
    const cell = (row: number, field: string) => lines.locator(`[data-field="lines.${row}.${field}"] input`)
    for (const [i, name, qty, price] of [
      [0, '笔记本电脑', '10', '1500'],
      [1, '扩展坞', '2', '500'],
    ] as const) {
      await lines.locator('[data-action="add-row"]').click()
      await cell(i, 'item_name').fill(name)
      await cell(i, 'quantity').fill(qty)
      await cell(i, 'unit_price').fill(price)
    }
    await expect(lines.locator('[data-total="subtotal"]')).toContainText(/16,?000/)
    await page.locator('[data-action="submit"]').click()
    await expect(page).toHaveURL(/\/objects\/purchase_request\/[0-9a-f-]{36}$/)
    const reqRecord = page.url().split('/').at(-1) ?? ''
    await expect(page.locator('[data-lines-table]').first()).toContainText('扩展坞')

    // ② 提交审批（需要期望到货日期），部门经理同意
    let cur = await requester.must(`${app}.purchase_request.get`, { id: reqRecord, expand: ['lines'] })
    expect(cur.lines_total).toBe('16000.00')
    expect((cur.lines as unknown[]).length).toBe(2)
    const due = new Date(Date.now() + 14 * 86_400_000).toISOString().slice(0, 10)
    await requester.must(`${app}.purchase_request.update`, {
      id: reqRecord,
      row_version: cur.row_version,
      required_date: due,
    })
    cur = await requester.must(`${app}.purchase_request.get`, { id: reqRecord })
    await requester.must(`${app}.purchase_request.submit`, { id: reqRecord, row_version: cur.row_version })
    const boss = await Session.login(baseURL ?? '', bossName, PASS)
    try {
      await eventually('部门经理收到审批任务并同意', 90_000, async () => {
        const tasks = (await boss.call(`${app}.approval.list_tasks`, {})).body.items as
          | Array<{ taskId: string }>
          | undefined
        for (const t of tasks ?? []) {
          await boss.must(`${app}.approval.decide`, { taskId: t.taskId, decision: 'approve', comment: '同意' })
        }
        return (await admin.must(`${app}.purchase_request.get`, { id: reqRecord })).status === 'approved'
      })
    } finally {
      await boss.dispose()
    }

    // ③ 采购员（应用管理员）：详情页 "生成采购订单"，笔记本只转 6 台
    await loginAs(adminUser, adminPass)
    await page.goto(`/a/${app}/objects/purchase_request/${reqRecord}`)
    await page.locator('[data-action-name="to_order"]').first().click()
    let dialog = page.getByRole('dialog', { name: '生成采购订单' })
    await expect(dialog).toContainText('笔记本电脑')
    await dialog.getByLabel('第 1 行 本次数量').fill('6')
    await page.locator('[data-action="convert-submit"]').click()
    await expect(page).toHaveURL(/\/objects\/purchase_order\/[0-9a-f-]{36}$/)
    const order = page.url().split('/').at(-1) ?? ''
    const po = await admin.must(`${app}.purchase_order.get`, { id: order, expand: ['lines'] })
    const poLines = po.lines as Array<{ item_name: string; quantity: number }>
    expect(poLines.find((l) => l.item_name === '笔记本电脑')?.quantity).toBe(6)
    const after = await admin.must(`${app}.purchase_request.get`, { id: reqRecord, expand: ['lines'] })
    const laptop = (after.lines as Array<{ item_name: string; converted_qty: number }>).find(
      (l) => l.item_name === '笔记本电脑',
    )
    expect(laptop?.converted_qty).toBe(6)

    // ④ 再次打开对话框：笔记本只剩 4 台可转
    await page.goto(`/a/${app}/objects/purchase_request/${reqRecord}`)
    await page.locator('[data-action-name="to_order"]').first().click()
    dialog = page.getByRole('dialog', { name: '生成采购订单' })
    await expect(dialog.getByLabel('第 1 行 本次数量')).toHaveValue('4')
  } finally {
    await admin.dispose()
  }
})
