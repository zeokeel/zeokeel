// 对话卡片（第 21.3.4 节，ADR-275～278）：记录卡片 / 列表卡片（查看全部带筛选）/ 图表卡片（切换表格、复制数据、暗色）/
// 嵌入表单（提交即回答，之后出现新建记录的卡片）；移动端 H5 简化布局。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (!SHOTS) return
  await animationsSettled(page)
  // 图表是 canvas 动画（约 1 秒），CSS 动画检测覆盖不到
  if ((await page.locator('canvas').count()) > 0) await page.waitForTimeout(1200)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

async function ask(page: Page, text: string) {
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

test('1440：查看商机给出记录卡片与列表卡片，"打开" 进详情、"查看全部" 带筛选 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '看一下甲公司扩容这个商机')
  const rec = page.locator('[data-zk="chat-record-card"]').first()
  await expect(rec.locator('[data-zk="chat-record-title"]')).toContainText('甲公司扩容')
  await expect(rec.locator('[data-zk="chat-card-eyebrow"]')).toContainText('商机')
  await expect(rec.locator('[data-zk="status"]').first()).toBeVisible()
  // 不显示记录 ID
  await expect(rec).not.toContainText(/[0-9a-f]{8}-[0-9a-f]{4}/)
  const list = page.locator('[data-zk="chat-list-card"]').first()
  await expect(list.locator('[data-action="chat-list-row"]').first()).toBeVisible()
  await expect(list.locator('[data-zk="chat-list-total"]')).toContainText('条')
  await shot(page, 'cards-01-record-list-1440', true)

  await list.locator('[data-action="chat-list-view-all"]').click()
  await expect(page).toHaveURL(/\/a\/crm\/objects\/opportunity\?filter=/)
  await expect(page.locator('[data-zk="list-assistant-filter"]')).toBeVisible()
  await shot(page, 'cards-02-list-filtered-1440')

  await page.goBack()
  await page.locator('[data-zk="chat-record-card"] [data-action="chat-card-open"]').first().click()
  await expect(page).toHaveURL(/\/a\/crm\/objects\/opportunity\/[^/?]+$/)
})

test('1440 浅色 / 暗色：统计给出聚合图表与助理整理的饼图，可切换表格、复制数据 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '统计各阶段商机金额')
  const charts = page.locator('[data-zk="chat-chart-card"]')
  await expect(charts).toHaveCount(2)
  await expect(charts.nth(0).locator('canvas, svg').first()).toBeVisible()
  await expect(charts.nth(1).locator('[data-zk="chat-chart-title"]')).toHaveText('各区域销售额占比')
  await expect(charts.nth(1).locator('[data-zk="chat-chart-note"]')).toContainText('由助理整理')
  await shot(page, 'cards-03-charts-1440', true)

  const pie = charts.nth(1)
  await pie.locator('[data-action="chat-chart-toggle"]').click()
  const table = pie.locator('[data-zk="chat-chart-table"]')
  await expect(table).toContainText('华东')
  await expect(table).toContainText('86')
  await pie.locator('[data-action="chat-chart-copy"]').click()
  const copied = await page.evaluate(() => navigator.clipboard.readText())
  expect(copied).toContain('华东\t86')
  await shot(page, 'cards-04-chart-table-1440', true)
})

test('暗色 1440：图表卡片随主题配色 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '统计各阶段商机金额')
  const card = page.locator('[data-zk="chat-chart-card"]').first()
  await expect(card.locator('canvas, svg').first()).toBeVisible()
  // 主题切换后只保留一个图表实例（不叠两层画布）
  const pie = page.locator('[data-zk="chat-chart-card"]').nth(1)
  await expect(pie.locator('canvas')).toHaveCount(1)
  const bg = await card.evaluate((el) => getComputedStyle(el).backgroundColor)
  const [r = 255, g = 255, b = 255] = (bg.match(/\d+/g) ?? []).map(Number)
  expect((r + g + b) / 3).toBeLessThan(100)
  await shot(page, 'cards-05-charts-dark-1440', true)
})

test('1440：嵌入表单——必填校验、提交即回答、随后出现新建客户的记录卡片 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await ask(page, '帮我登记一个客户')
  const form = page.locator('[data-zk="chat-form-card"]')
  await expect(form.locator('[data-zk="chat-form-title"]')).toHaveText('新客户的信息')
  await expect(form).toContainText('用于：新建客户')
  await shot(page, 'cards-06-form-1440', true)

  // 必填未填：不提交
  await form.locator('[data-action="chat-form-submit"]').click()
  await expect(form.locator('[data-zk="chat-form-required"]')).toBeVisible()
  expect(backend.callsOf('platform.agent.task.answer')).toHaveLength(0)

  await form.getByLabel('客户名称').fill('丙公司')
  await form.locator('[data-action="chat-form-submit"]').click()
  await expect(form).toHaveAttribute('data-answered', 'true')
  const answer = backend.callsOf('platform.agent.task.answer')[0]?.args as { answers: Record<string, unknown> }
  expect(answer.answers.form_1_1).toMatchObject({ name: '丙公司', level: 'B' })
  const rec = page.locator('[data-zk="chat-record-card"]').last()
  await expect(rec.locator('[data-zk="chat-record-title"]')).toContainText('丙公司')
  await expect(rec).toContainText('已新建')
  await shot(page, 'cards-07-form-submitted-1440', true)
})

test('移动端 H5 375：记录 / 列表 / 图表卡片与表单卡片（简化布局） @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  const send = async (text: string) => {
    await page.goto('/m/assistant/new')
    await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill(text)
    await page.locator('[data-action="m-assistant-send"]').click()
  }
  await send('看一下甲公司扩容这个商机')
  await expect(page.locator('[data-zk="m-record-card"]')).toContainText('甲公司扩容')
  await expect(page.locator('[data-zk="m-list-card"] [data-action="m-list-row"]').first()).toBeVisible()
  await noHorizontalScroll(page)
  await shot(page, 'cards-08-mobile-record-375', true)

  await send('统计各阶段商机金额')
  await expect(page.locator('[data-zk="m-chart-card"]')).toHaveCount(2)
  await expect(page.locator('[data-zk="m-chart-card"]').nth(1)).toContainText('各区域销售额占比')
  await noHorizontalScroll(page)
  await shot(page, 'cards-09-mobile-chart-375', true)

  await send('帮我登记一个客户')
  const form = page.locator('[data-zk="m-form-card"]')
  await expect(form).toContainText('新客户的信息')
  await form.locator('input').first().fill('丁公司')
  await form.locator('[data-action="m-form-submit"]').click()
  await expect(form).toHaveAttribute('data-answered', 'true')
  await expect(page.locator('[data-zk="m-record-card"]').last()).toContainText('丁公司')
  await noHorizontalScroll(page)
  await shot(page, 'cards-10-mobile-form-375', true)
})
