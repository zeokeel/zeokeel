// 定时任务（真实后端 + 测试替身模型 fakellm，第 21.13 节，ADR-252～255）：
// 1) 对话里说 "每个工作日 9 点帮我汇总待办" → 助理调用 platform.agent.routine.create → 对话出现确认卡（名称、时间描述、要做的事），
//    本用例只核对确认卡，不代员工点 "允许"。
// 2) 定时任务页新建 "每 1 分钟"（管理员先把最短间隔设为 1 分钟）→ 立即运行 → 任务来源 routine、运行记录完成、固定对话里有结果、通知。
// 3) 等调度器按时触发一次（trigger = schedule，同一时间点只触发一次）。
// 4) 管理员 /admin/routines 看到该定时任务并暂停；员工页显示 "管理员已暂停"。用量按用途 "定时任务" 记账。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, PASSWORDS, pickOption, sql, realTest as test } from '../../support/real.ts'

const shot = (page: Page, name: string) =>
  page.screenshot({ path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`) })

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

const INSTRUCTION = '定时任务验收：汇总我今天的待办'

test('定时任务：对话里创建出现确认卡；定时任务页新建 → 立即运行 → 按时运行 → 管理员暂停 @real', async ({
  page,
  world,
  loginAs,
}) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.setTimeout(300_000)
  for (const [key, value] of Object.entries({
    'assistant.provider': 'openai_compatible',
    'assistant.base_url': `${process.env.ZEOKEEL_E2E_FAKELLM_URL}/v1`,
    'assistant.api_key': FAKELLM_API_KEY,
    'assistant.model': 'fakellm',
    'agent.routine_min_interval_minutes': 1,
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
          name: 'chat-create',
          match: '每个工作日 9 点帮我汇总待办',
          turns: [
            {
              toolCalls: [
                {
                  id: 'r1',
                  name: 'platform.agent.routine.create',
                  arguments: {
                    name: '每日待办汇总',
                    instruction: '汇总我今天的待办，按紧急程度排序后告诉我',
                    schedule: { kind: 'workdays', time: '09:00' },
                  },
                },
              ],
            },
            { text: '已经帮你建好了。' },
          ],
        },
        // 定时任务固定对话（ADR-253）：每次运行都带上之前的答复，fakellm 按历史里的 assistant 条数取轮次，这里给足轮次
        {
          name: 'routine-run',
          match: INSTRUCTION,
          turns: Array.from({ length: 8 }, () => ({ text: '今天有 3 条待办，其中 1 条今天到期。' })),
        },
      ],
    }),
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1', PASSWORDS.sales1)

  // 1) 对话里创建：出现确认卡（名称、"每个工作日 09:00"、要做的事），不代为允许
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible({ timeout: 20_000 })
  await page.locator('[data-zk="assistant-input"]').fill('每个工作日 9 点帮我汇总待办发给我')
  await page.locator('[data-action="assistant-send"]').click()
  const card = page.locator('[data-zk="assistant-confirm-card"]')
  await expect(card).toContainText('每个工作日 09:00', { timeout: 60_000 })
  await expect(card).toContainText('每日待办汇总')
  await expect(card).toContainText('汇总我今天的待办')
  await shot(page, 'real-routine-01-chat-confirm')

  // 2) 定时任务页新建 "每 1 分钟"
  await page.goto('/assistant/routines')
  await page.locator('[data-action="routine-new"]').click()
  const editor = page.locator('.ant-drawer').filter({ has: page.locator('[data-field="routine-name"]') })
  await editor.locator('[data-field="routine-name"]').fill('每分钟待办汇总')
  await editor.locator('[data-field="routine-instruction"]').fill(INSTRUCTION)
  await editor
    .locator('.ant-radio-button-wrapper')
    .filter({ has: page.locator('[data-kind="interval"]') })
    .click()
  await editor.locator('[data-field="routine-every"]').click()
  await pickOption(page, /^1 分钟$/)
  await expect(editor.locator('[data-zk="routine-preview"]')).toContainText('每分钟')
  await expect(editor.locator('[data-zk="routine-preview"] li')).toHaveCount(3)
  await shot(page, 'real-routine-02-editor')
  // 避开整分钟边界再保存：「立即运行」与调度器在同一分钟会互相抢先（先到者运行、后到者写 skipped 并成为
  // "最近一次运行"，即使先到的运行随后 done 也看不到）；保存后在整分钟刚过，下一分钟边界还有 ≥50 秒。
  const intoMinute = Date.now() % 60_000
  if (intoMinute < 1_200 || intoMinute > 8_000) {
    await page.waitForTimeout(intoMinute < 1_200 ? 1_200 - intoMinute : 61_200 - intoMinute)
  }
  await editor.locator('[data-action="routine-save"]').click()
  const row = page.locator('[data-zk="routine-table"] tbody tr').filter({ hasText: '每分钟待办汇总' })
  await expect(row.locator('[data-zk="routine-desc"]')).toHaveText('每分钟')

  // 3) 立即运行 → 运行记录完成 → 固定对话里有结果
  await row.locator('[data-action="routine-run-now"]').click()
  await expect(page.getByText('已开始运行，结果会写到定时任务的对话里')).toBeVisible()
  await expect
    .poll(
      async () => {
        await page.reload()
        return row.locator('[data-run]').first().getAttribute('data-run')
      },
      { timeout: 90_000, intervals: [2000] },
    )
    .toBe('done')
  await row.locator('[data-action="routine-last-run"]').click()
  const runs = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="routine-run"]') })
  await expect(runs.locator('[data-zk="routine-run"]').first()).toContainText('手动运行')
  await expect(runs.locator('[data-zk="routine-run"]').first()).toContainText('今天有 3 条待办')
  await shot(page, 'real-routine-03-runs')
  await runs.locator('[data-action="routine-run-open"]').first().click()
  await expect(page).toHaveURL(/\/assistant\/c\//)
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('定时任务「每分钟待办汇总」（手动运行）', {
    timeout: 20_000,
  })
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('今天有 3 条待办', { timeout: 30_000 })
  await shot(page, 'real-routine-04-conversation')

  // 平台侧：任务来源 routine、通知、用量用途 routine
  const db = (q: string) => sql(q)?.trim()
  if (process.env.ZEOKEEL_E2E_PG_CONTAINER) {
    expect(
      db(`SELECT count(*) FROM platform.agent_task t JOIN platform.agent_routine_run r ON r.task_id = t.id
           WHERE t.source::text LIKE '%routine%'`),
    ).not.toBe('0')
    expect(
      db(`SELECT count(*) FROM platform.notification WHERE title LIKE '定时任务「每分钟待办汇总」已完成%'`),
    ).not.toBe('0')
    expect(db(`SELECT count(*) FROM platform.usage_record WHERE purpose = 'routine'`)).not.toBe('0')
  }

  // 4) 等调度器按时触发（每分钟一次）
  await expect
    .poll(
      () =>
        db(`SELECT count(*) FROM platform.agent_routine_run r JOIN platform.agent_routine a ON a.id = r.routine_id
             WHERE a.name = '每分钟待办汇总' AND r.trigger = 'schedule' AND r.status = 'done'`) ?? '1',
      { timeout: 150_000, intervals: [5000] },
    )
    .not.toBe('0')
  if (process.env.ZEOKEEL_E2E_PG_CONTAINER) {
    // 同一时间点只触发一次
    expect(
      db(`SELECT count(*) FROM (SELECT scheduled_at FROM platform.agent_routine_run WHERE trigger = 'schedule'
            GROUP BY routine_id, scheduled_at HAVING count(*) > 1) d`),
    ).toBe('0')
  }
  await page.goto('/assistant/routines')
  await expect(row).toBeVisible()
  await row.locator('[data-action="routine-last-run"]').click()
  const scheduled = runs.locator('[data-zk="routine-run"]').filter({ hasText: '按时运行' }).first()
  await expect(scheduled.locator('[data-run="done"]')).toBeVisible({ timeout: 30_000 })
  await expect(scheduled).toContainText('今天有 3 条待办')
  await page.waitForTimeout(500) // 抽屉动画结束再截图
  await shot(page, 'real-routine-05-scheduled-run')
  await page.keyboard.press('Escape')

  // 5) 管理员暂停
  const adminPage = await page.context().browser()?.newPage()
  if (!adminPage) throw new Error('无法打开管理员页面')
  await adminPage.setViewportSize({ width: 1440, height: 900 })
  await adminPage.context().addCookies(await world.admin.cookies())
  await adminPage.goto(`${world.baseURL}/admin/routines`)
  const adminRow = adminPage.locator('[data-zk="admin-routine-table"] tbody tr').filter({ hasText: '每分钟待办汇总' })
  await expect(adminRow).toBeVisible({ timeout: 20_000 })
  await adminRow.locator('[data-action="admin-routine-pause"]').click()
  await adminPage.locator('[data-field="admin-routine-reason"]').fill('验收结束，先停掉')
  await adminPage.locator('[data-action="admin-routine-pause-confirm"]').click()
  await expect(adminRow.locator('[data-zk="routine-state"]')).toHaveAttribute('data-state', 'adminPaused')
  await shot(adminPage, 'real-routine-06-admin')
  await adminPage.close()

  await page.reload()
  await expect(row).toContainText('管理员已暂停这个定时任务：验收结束，先停掉')
  await expect(row.locator('[data-action="routine-toggle"]')).toBeDisabled()
  await shot(page, 'real-routine-07-employee-admin-paused')
})
