// 事件触发的定时任务（真实后端 + fakellm，第 21.13.2 节，ADR-284～286）：
// 员工在定时任务页选 "当发生某事时 → 记录新建或变化"，业务化选择 客户关系管理 · 客户 · 新建，条件 行业 等于 金融 →
// 以员工身份新建一个金融客户：约半分钟内（目标刷新 30 秒）触发一次，运行记录显示 "触发：…"，固定对话里有结果；
// 新建一个 信息技术 客户不触发（条件不满足）。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, PASSWORDS, sql, realTest as test } from '../../support/real.ts'

const shot = (page: Page, name: string) =>
  page.screenshot({ path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`) })

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

const INSTRUCTION = '事件触发验收：给新客户写一段欢迎语'

async function pick(page: Page, field: string, label: string | RegExp) {
  await page.locator(`.ant-drawer [data-field="${field}"]`).click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: label }).first().click()
}

test('事件触发：新建满足条件的客户时以员工身份运行一次；不满足条件不触发 @real', async ({ page, world, loginAs }) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.skip(!process.env.ZEOKEEL_E2E_PG_CONTAINER, '需要直接查询平台库核对运行记录')
  test.setTimeout(300_000)
  for (const [key, value] of Object.entries({
    'assistant.provider': 'openai_compatible',
    'assistant.base_url': `${process.env.ZEOKEEL_E2E_FAKELLM_URL}/v1`,
    'assistant.api_key': FAKELLM_API_KEY,
    'assistant.model': 'fakellm',
  })) {
    await world.admin.confirmAndCall('platform.settings.update', { key, value })
  }
  await expect
    .poll(async () => (await world.admin.call('platform.assistant.status')).body.configured, { timeout: 30_000 })
    .toBe(true)
  await fakellm('/_fakellm/reset', { method: 'POST' })
  await fakellm('/_fakellm/script', {
    method: 'POST',
    body: JSON.stringify({
      cases: [
        {
          name: 'routine-event',
          match: INSTRUCTION,
          turns: Array.from({ length: 8 }, () => ({ text: '欢迎语已写好：感谢选择我们。' })),
        },
      ],
    }),
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  const sales = await loginAs('sales1', PASSWORDS.sales1)
  const stamp = Date.now().toString(36)
  const name = `新金融客户欢迎-${stamp}`

  // 1) 新建：当发生某事时 → 客户关系管理 · 客户 · 新建，且 行业 等于 金融
  await page.goto('/assistant/routines')
  await page.locator('[data-action="routine-new"]').click()
  const editor = page.locator('.ant-drawer').filter({ has: page.locator('[data-field="routine-name"]') })
  await editor.locator('[data-field="routine-name"]').fill(name)
  await editor.locator('[data-field="routine-instruction"]').fill(INSTRUCTION)
  await editor
    .locator('.ant-radio-button-wrapper')
    .filter({ has: page.locator('[data-mode="event"]') })
    .click()
  await pick(page, 'routine-trigger-app', '客户关系管理')
  await pick(page, 'routine-trigger-object', /^客户$/)
  await editor.locator('[data-action="routine-add-condition"]').click()
  const cond = editor.locator('[data-zk="routine-condition"]').first()
  await cond.locator('[data-field="routine-condition-field"]').click()
  await page
    .locator('.ant-select-dropdown:visible .ant-select-item-option')
    .filter({ hasText: /^行业$/ })
    .click()
  await cond.locator('[data-field="routine-condition-value"]').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '金融' }).click()
  await shot(page, 'real-r5task-01-event-editor')
  await editor.locator('[data-action="routine-save"]').click()
  await expect(page.getByText('已创建定时任务，发生对应的事时会自动运行')).toBeVisible()
  const row = page.locator('[data-zk="routine-table"] tbody tr').filter({ hasText: name })
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText('当「客户」新建时，且 行业 等于 金融')
  await expect(row.locator('[data-zk="routine-on-event"]')).toBeVisible()

  // 2) 等目标刷新（30 秒）后以员工身份新建：一个 信息技术 客户（不满足条件）、一个 金融 客户（满足）
  await page.waitForTimeout(35_000)
  await sales.must('crm.customer.create', { name: `非目标客户-${stamp}`, industry: 'it' })
  await sales.must('crm.customer.create', { name: `金融客户-${stamp}`, industry: 'finance' })

  const db = (q: string) => sql(q)?.trim()
  const runs = (extra = '') =>
    db(`SELECT count(*) FROM platform.agent_routine_run r JOIN platform.agent_routine a ON a.id = r.routine_id
         WHERE a.name = '${name}' AND r.trigger = 'event' ${extra}`) ?? '0'
  await expect.poll(() => runs(`AND r.status = 'done'`), { timeout: 150_000, intervals: [3000] }).toBe('1')
  expect(runs()).toBe('1')
  expect(
    db(`SELECT r.subject_title FROM platform.agent_routine_run r JOIN platform.agent_routine a ON a.id = r.routine_id
         WHERE a.name = '${name}' AND r.trigger = 'event'`),
  ).toContain(`金融客户-${stamp}`)
  // 任务以员工身份、来源 routine
  expect(
    db(`SELECT count(*) FROM platform.agent_task t JOIN platform.agent_routine_run r ON r.task_id = t.id
         JOIN platform.agent_routine a ON a.id = r.routine_id
        WHERE a.name = '${name}' AND t.user_id = a.user_id AND t.source::text LIKE '%routine%'`),
  ).toBe('1')

  // 3) 页面：运行记录 "触发：…"，结果写进固定对话
  await page.reload()
  await row.locator('[data-action="routine-last-run"]').click()
  const drawer = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="routine-run"]') })
  await expect(drawer.locator('[data-zk="routine-run"]').first()).toContainText(`金融客户-${stamp}`)
  await expect(drawer.locator('[data-zk="routine-run"]').first()).toContainText('欢迎语已写好')
  await page.waitForTimeout(500)
  await shot(page, 'real-r5task-02-event-run')
  await drawer.locator('[data-action="routine-run-open"]').first().click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('被触发', { timeout: 20_000 })
  await shot(page, 'real-r5task-03-conversation')

  // 收尾：删除，避免影响其他用例
  const list = await sales.must('platform.agent.routine.list')
  const mine = (list.items as Array<{ id: string; name: string }>).find((r) => r.name === name)
  if (mine) await sales.call('platform.agent.routine.delete', { routineId: mine.id })
})
