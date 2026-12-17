// 定时任务（第 21.13 节，ADR-252～255）：
// 员工：AI 工作台左栏 "定时任务" → 空状态预设 → 新建抽屉（业务化频率 + 实时预览下次运行）→ 列表显示 "每周一、周三 08:30" →
// 立即运行 → 运行记录（结果摘要、打开对话）→ 暂停 / 恢复 → 编辑 → 删除；不出现 cron 或能力名。
// 管理员：/admin/routines 概况卡片与全员列表 → 填原因暂停 → 员工列表显示 "管理员已暂停" 且不能自行恢复。
// 事件触发（第 21.13.2 节，ADR-284～286）：触发方式 "当发生某事时" → 记录新建或变化（应用、数据、情况、条件）/ 日期快到时。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { fireEvent, installRoutines } from '../../mock/routines.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

/** 频率单选（data-kind 落在隐藏的 input 上，点外层按钮）。 */
function kind(page: Page, k: string) {
  return page.locator('.ant-drawer .ant-radio-button-wrapper').filter({ has: page.locator(`[data-kind="${k}"]`) })
}

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

test('员工新建、运行、暂停、编辑、删除定时任务；管理员暂停 @mock', async ({ page, context, backend, loginAs }) => {
  const routines = installRoutines(backend)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')

  // 1) 左栏入口 → 空状态三个预设
  await page.locator('[data-action="assistant-routines-link"]').click()
  await expect(page).toHaveURL(/\/assistant\/routines$/)
  await expect(page.getByText('还没有定时任务')).toBeVisible()
  await expect(page.locator('[data-zk="routine-presets"] [data-preset]')).toHaveCount(3)

  // 2) 用预设新建，改为 "每周一、周三 08:30"：预览随之变化
  await page.locator('[data-preset="todo"] [data-action="routine-use-preset"]').click()
  const editor = page.locator('.ant-drawer').filter({ has: page.locator('[data-field="routine-name"]') })
  await expect(editor.locator('[data-field="routine-name"]')).toHaveValue('每日待办汇总')
  await expect(editor.locator('[data-zk="routine-preview"]')).toContainText('每个工作日 09:00')
  await kind(page, 'weekly').click()
  await editor.getByLabel('周三').check()
  await editor.locator('[data-field="routine-time"]').fill('08:30')
  await expect(editor.locator('[data-zk="routine-preview"]')).toContainText('每周一、周三 08:30')
  await expect(editor.locator('[data-zk="routine-preview"] li')).toHaveCount(3)
  await shot(page, '01-routine-editor')
  await editor.locator('[data-action="routine-save"]').click()
  await expect(page.getByText(/已创建定时任务，下次运行/)).toBeVisible()

  const row = page.locator('[data-zk="routine-table"] tbody tr').filter({ hasText: '每日待办汇总' })
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText('每周一、周三 08:30')
  await expect(row).toContainText('还没运行过')
  await expect(page.locator('[data-zk="routine-quota"]')).toContainText('已用 1 / 20 个')
  await expect(page.locator('body')).not.toContainText('platform.agent')
  await expect(page.locator('body')).not.toContainText('* * *')

  // 3) 立即运行 → 最近一次 "已完成" → 运行记录显示摘要与 "打开对话"
  await row.locator('[data-action="routine-run-now"]').click()
  await expect(page.getByText('已开始运行，结果会写到定时任务的对话里')).toBeVisible()
  await expect(row.locator('[data-run="done"]')).toBeVisible()
  await row.locator('[data-action="routine-last-run"]').click()
  const runs = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="routine-run"]') })
  await expect(runs.locator('[data-zk="routine-run"]')).toHaveCount(1)
  await expect(runs).toContainText('手动运行')
  await expect(runs).toContainText('今天有 3 条待办')
  await expect(runs.locator('[data-action="routine-run-open"]')).toBeVisible()
  await shot(page, '02-routine-runs')
  await page.keyboard.press('Escape')
  await expect(runs).toBeHidden()

  // 4) 暂停 / 恢复
  await row.locator('[data-action="routine-toggle"]').click()
  await expect(page.locator('.ant-message').getByText('已暂停', { exact: true })).toBeVisible()
  await expect(row.locator('[data-zk="routine-state"]')).toHaveAttribute('data-state', 'paused')
  await row.locator('[data-action="routine-toggle"]').click()
  await expect(page.locator('.ant-message').getByText('已恢复', { exact: true })).toBeVisible()
  expect(routines.routines[0]?.enabled).toBe(true)

  // 5) 编辑：改为每天 07:00
  await row.locator('[data-action="routine-edit"]').click()
  await expect(editor.locator('[data-field="routine-time"]')).toHaveValue('08:30')
  await kind(page, 'daily').click()
  await editor.locator('[data-field="routine-time"]').fill('07:00')
  await editor.locator('[data-action="routine-save"]').click()
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText('每天 07:00')
  await shot(page, '03-routine-list')

  // 6) 管理员：概况与列表 → 填原因暂停
  await loginAs('admin')
  await page.goto('/admin/routines')
  await expect(page.locator('[data-zk="admin-routine-summary"]')).toContainText('定时任务总数')
  const adminRow = page.locator('[data-zk="admin-routine-table"] tbody tr').filter({ hasText: '每日待办汇总' })
  await expect(adminRow).toContainText('每天 07:00')
  await adminRow.locator('[data-action="admin-routine-pause"]').click()
  await page.locator('[data-field="admin-routine-reason"]').fill('调用量异常，请先联系 IT')
  await shot(page, '04-admin-pause')
  await page.locator('[data-action="admin-routine-pause-confirm"]').click()
  await expect(adminRow.locator('[data-zk="routine-state"]')).toHaveAttribute('data-state', 'adminPaused')
  await expect(adminRow).toContainText('调用量异常')
  await expect(page.locator('[data-action="admin-routine-usage"]')).toHaveAttribute('href', /purpose=routine/)

  // 7) 员工：显示 "管理员已暂停"，开关不可用、不能立即运行
  await loginAs('sales1')
  await page.goto('/assistant/routines')
  await expect(row).toContainText('管理员已暂停这个定时任务：调用量异常，请先联系 IT')
  await expect(row.locator('[data-action="routine-toggle"]')).toBeDisabled()
  await expect(row.locator('[data-action="routine-run-now"]')).toHaveCount(0)

  // 8) 删除
  await row.locator('[data-action="row-more"]').click()
  await page.locator('[data-action="routine-delete"]').click()
  await page
    .getByRole('button', { name: /确\s*定|删\s*除|OK/ })
    .last()
    .click()
  await expect(page.getByText('还没有定时任务')).toBeVisible()
  expect(routines.routines).toHaveLength(0)
})

/** 抽屉里 Select 选择一项（按显示文字）。 */
async function pick(page: Page, field: string, label: string) {
  await page.locator(`.ant-drawer [data-field="${field}"]`).click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: label }).first().click()
}

test('事件触发：商机赢单时起草感谢邮件；合同类日期快到时提醒 @mock', async ({ page, context, backend, loginAs }) => {
  const routines = installRoutines(backend)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/routines')
  await page.locator('[data-action="routine-new"]').click()
  const editor = page.locator('.ant-drawer').filter({ has: page.locator('[data-field="routine-name"]') })
  await editor.locator('[data-field="routine-name"]').fill('赢单跟进')
  await editor.locator('[data-field="routine-instruction"]').fill('给客户起草一封感谢邮件，先给我看')

  // 1) 触发方式：当发生某事时 → 记录新建或变化（缺省）
  await editor
    .locator('.ant-radio-button-wrapper')
    .filter({ has: page.locator('[data-mode="event"]') })
    .click()
  await expect(editor.locator('[data-zk="routine-trigger-event"]')).toBeVisible()
  await expect(editor.locator('[data-zk="routine-preview"]')).toHaveCount(0)
  // 没选应用就保存：提示
  await editor.locator('[data-action="routine-save"]').click()
  await expect(editor.getByText('请选择应用')).toBeVisible()

  // 2) 业务化选择：应用、数据、情况（状态变化）、条件 阶段 等于 赢单
  await pick(page, 'routine-trigger-app', '客户关系管理')
  await pick(page, 'routine-trigger-object', '商机')
  await editor.getByRole('checkbox', { name: '新建', exact: true }).uncheck()
  await editor.getByRole('checkbox', { name: '状态变化', exact: true }).check()
  await editor.locator('[data-action="routine-add-condition"]').click()
  const cond = editor.locator('[data-zk="routine-condition"]').first()
  await cond.locator('[data-field="routine-condition-field"]').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '阶段' }).first().click()
  await cond.locator('[data-field="routine-condition-value"]').click()
  // 按完整选项名点：上一个（字段）下拉正在收起时仍算可见，其中的 "赢单日期" 也含 "赢单"，会点到正在消失的选项
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option[title="赢单"]').click()
  await expect(editor.locator('[data-zk="routine-trigger-hint"]')).toContainText('你看不到的记录不会触发')
  await expect(editor).not.toContainText('opportunity')
  await shot(page, 'r5task-01-event-editor')
  await editor.locator('[data-action="routine-save"]').click()
  await expect(page.getByText('已创建定时任务，发生对应的事时会自动运行')).toBeVisible()

  const saved = routines.routines[0]
  expect(saved?.trigger).toMatchObject({
    kind: 'record',
    app: 'crm',
    object: 'opportunity',
    events: ['transitioned'],
    filter: { field: 'stage', op: 'eq', value: 'won' },
    labels: { app: '客户关系管理', object: '商机', filter: '阶段 等于 赢单' },
  })
  const row = page.locator('[data-zk="routine-table"] tbody tr').filter({ hasText: '赢单跟进' })
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText('当「商机」状态流转时，且 阶段 等于 赢单')
  await expect(row.locator('[data-zk="routine-on-event"]')).toHaveText('有事件时')
  await expect(row.locator('[data-action="routine-run-now"]')).toHaveCount(0)

  // 3) 一次事件触发后：运行记录显示 "触发：…"
  fireEvent(routines, saved?.id ?? '', '商机「华东大单」', '已起草感谢邮件，等你确认后发送。')
  await page.reload()
  await row.locator('[data-action="routine-last-run"]').click()
  const runs = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="routine-run"]') })
  await expect(runs).toContainText('触发：商机「华东大单」')
  await shot(page, 'r5task-02-event-runs')
  await page.keyboard.press('Escape')

  // 4) 编辑：表单还原；改为 "日期快到时"：赢单日期 前 7 天，每天 08:30 检查
  await row.locator('[data-action="routine-edit"]').click()
  await expect(editor.locator('[data-zk="routine-condition"]')).toHaveCount(1)
  await editor.locator('[data-field="routine-event-kind"] [data-kind="date"]').check()
  await pick(page, 'routine-trigger-datefield', '赢单日期')
  await pick(page, 'routine-trigger-days', '7 天')
  await editor.locator('[data-field="routine-time"]').fill('08:30')
  await shot(page, 'r5task-03-date-editor')
  await editor.locator('[data-action="routine-save"]').click()
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText(
    '「商机」的 赢单日期 前 7 天（每天 08:30 检查），且 阶段 等于 赢单',
  )
  await row.locator('[data-action="routine-run-now"]').click()
  await expect(page.getByText('已检查：今天没有需要处理的记录')).toBeVisible()

  // 5) 收到新待办
  await row.locator('[data-action="routine-edit"]').click()
  await editor.locator('[data-field="routine-event-kind"] [data-kind="todo"]').check()
  await editor
    .locator('[data-field="routine-trigger-source"] .ant-radio-button-wrapper')
    .filter({ hasText: '审批' })
    .click()
  await editor.locator('[data-action="routine-save"]').click()
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText('收到新的审批待办时')
  await shot(page, 'r5task-04-list')
  await expect(page.locator('body')).not.toContainText('platform.agent')
})
