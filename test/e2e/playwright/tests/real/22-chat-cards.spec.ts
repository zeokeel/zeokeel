// 对话卡片（真实后端 + 测试替身模型 fakellm，第 21.3.4 节，ADR-275～278）：
// 1) 助理查看 / 查询客户 → 对话里出现记录卡片与列表卡片（内容以员工身份实时读取），"打开" 进详情；
// 2) 助理按等级统计客户 + present_chart → 两张图表卡片，可切换为表格；
// 3) 助理 present_form → 员工在对话里填表提交 → 任务继续，模型收到结构化回答。
// fakellm 的回答由剧本给出；本用例验证的是平台侧 "工具结果带卡片标识 → 前端按员工权限读取并渲染 → 表单回答回到任务" 链路。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, PASSWORDS, Session, realTest as test } from '../../support/real.ts'

const shot = (page: Page, name: string) =>
  page.screenshot({
    path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`),
    fullPage: true,
  })

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

interface RecordedRequest {
  case?: string
  messages: Array<{ role: string; content: string }>
}

async function ask(page: Page, text: string) {
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

test('助理结果以记录 / 列表 / 图表卡片与嵌入表单呈现 @real', async ({ page, world, loginAs, baseURL }) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.setTimeout(240_000)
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

  // 员工本人名下的一个客户（卡片内容以员工身份读取）。用 sales2：sales1 在前面定时任务 / 待办用例里留有
  // 等待确认 / 回答的任务，会把每用户并行任务数占满（此时发消息会提示 "已有 3 件事在进行"）。
  const sales = await Session.login(baseURL ?? '', 'sales2', PASSWORDS.sales2)
  const name = `卡片客户${Date.now().toString(36)}`
  const created = await sales.call('crm.customer.create', { name })
  expect(created.status, JSON.stringify(created.body)).toBe(200)
  const id = String(created.body.id)

  await fakellm('/_fakellm/reset', { method: 'POST' })
  await fakellm('/_fakellm/script', {
    method: 'POST',
    body: JSON.stringify({
      cases: [
        {
          name: 'record',
          match: '看一下这个客户',
          turns: [
            {
              toolCalls: [
                { id: 'g1', name: 'crm.customer.get', arguments: { id } },
                {
                  id: 'q1',
                  name: 'crm.customer.query',
                  arguments: { filter: { field: 'name', op: 'eq', value: name } },
                },
              ],
            },
            { text: `${name} 的资料在上面。` },
          ],
        },
        {
          name: 'chart',
          match: '按等级统计客户',
          turns: [
            {
              toolCalls: [
                {
                  id: 'a1',
                  name: 'crm.customer.aggregate',
                  arguments: { groupBy: ['level'], metrics: [{ fn: 'count', as: 'n' }] },
                },
                {
                  id: 'p1',
                  name: 'present_chart',
                  arguments: {
                    type: 'bar',
                    title: '本季度各区域拜访次数',
                    categories: ['华东', '华北', '华南'],
                    series: [{ name: '拜访次数', values: [18, 9, 6] }],
                    unit: '次',
                  },
                },
              ],
            },
            { text: '重点客户最多；拜访集中在华东。' },
          ],
        },
        {
          name: 'form',
          match: '帮我登记客户信息',
          turns: [
            {
              toolCalls: [
                {
                  id: 'f1',
                  name: 'present_form',
                  arguments: {
                    title: '新客户的信息',
                    description: '填好后我来登记',
                    capability: 'crm.customer.create',
                    fieldNames: ['name', 'industry'],
                  },
                },
              ],
            },
            { text: '收到，信息已记下。' },
          ],
        },
      ],
    }),
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales2', PASSWORDS.sales2)

  // 1) 记录卡片 + 列表卡片
  await ask(page, '看一下这个客户的情况')
  const rec = page.locator('[data-zk="chat-record-card"]').first()
  await expect(rec.locator('[data-zk="chat-record-title"]')).toContainText(name, { timeout: 60_000 })
  await expect(rec.locator('[data-zk="chat-card-eyebrow"]')).toContainText('客户')
  await expect(rec).not.toContainText(id)
  const list = page.locator('[data-zk="chat-list-card"]').first()
  await expect(list.locator('[data-action="chat-list-row"]')).toHaveCount(1)
  await expect(list.locator('[data-zk="chat-list-total"]')).toContainText('1')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('的资料在上面', { timeout: 60_000 })
  await shot(page, 'real-cards-01-record-list')
  await rec.locator('[data-action="chat-card-open"]').click()
  await expect(page).toHaveURL(new RegExp(`/a/crm/objects/customer/${id}`))

  // 2) 图表卡片：聚合结果 + 助理整理的数据
  await ask(page, '按等级统计客户数量')
  const charts = page.locator('[data-zk="chat-chart-card"]')
  await expect(charts).toHaveCount(2, { timeout: 60_000 })
  await expect(charts.nth(0).locator('canvas, svg').first()).toBeVisible()
  await expect(charts.nth(1).locator('[data-zk="chat-chart-title"]')).toHaveText('本季度各区域拜访次数')
  await charts.nth(1).locator('[data-action="chat-chart-toggle"]').click()
  await expect(charts.nth(1).locator('[data-zk="chat-chart-table"]')).toContainText('华东')
  await shot(page, 'real-cards-02-charts')

  // 3) 嵌入表单：提交即回答，任务继续
  await ask(page, '帮我登记客户信息')
  const form = page.locator('[data-zk="chat-form-card"]')
  await expect(form.locator('[data-zk="chat-form-title"]')).toHaveText('新客户的信息', { timeout: 60_000 })
  await expect(form).toContainText('客户名称')
  await shot(page, 'real-cards-03-form')
  await form.getByLabel('客户名称').fill('表单里的新客户')
  await form.locator('[data-action="chat-form-submit"]').click()
  await expect(form).toHaveAttribute('data-answered', 'true')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('收到，信息已记下', { timeout: 60_000 })
  await shot(page, 'real-cards-04-form-answered')

  // 第六轮起对话结束后平台还会请模型起标题（ADR-333，同样命中剧本关键词）：只看任务本身的请求
  const reqs = ((await (await fakellm('/_fakellm/requests')).json()) as RecordedRequest[]).filter(
    (r) => !r.messages.some((m) => m.content.includes('请给这段对话起标题')),
  )
  const resumed = reqs.filter((r) => r.case === 'form').at(-1)
  const text = (resumed?.messages ?? []).map((m) => m.content).join('\n')
  expect(text).toContain('表单里的新客户')
  // 发给模型的记录 / 列表结果不含卡片（卡片只给前端）
  const rec2 = reqs.filter((r) => r.case === 'record').at(-1)
  expect((rec2?.messages ?? []).map((m) => m.content).join('\n')).not.toContain('"card"')
})
