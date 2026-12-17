// 第 14.10 节、ADR-056：应用站点顶栏的 "问数据"（AI 数据问答）；第 13.2.1 节、ADR-057：企业分词词典的维护。
import { expect, mockTest as test } from '../../support/fixtures.ts'

const answer = {
  conversationId: 'c-data-1',
  message: {
    id: 'm2',
    role: 'assistant',
    createdAt: '2026-12-12T02:00:00Z',
    parts: [
      { type: 'tool_call', id: 't1', tool: 'customer_aggregate', args: {}, ok: true, result: { rows: [] } },
      { type: 'text', text: '按行业统计：\n\n| 行业 | 客户数 |\n| --- | ---: |\n| 制造业 | 3 |\n| 零售 | 1 |' },
    ],
  },
}

test('问数据：顶栏入口、示例问题、以 mode: data 提问，表格回答与 "统计数据" 卡片 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  backend.on('crm.assistant.status', () => ({ configured: true }))
  backend.on('crm.assistant.conversation.list', () => ({ items: [] }))
  backend.on('crm.assistant.chat', () => answer)
  await loginAs('admin')
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/a/crm')
  const open = page.locator('[data-action="ask-data"]')
  // 侧栏应用标识行空间有限（第八轮审计）：问数据按钮改为图标按钮，文字进无障碍名称
  await expect(open).toHaveAccessibleName(/问数据/)
  await open.click()
  const drawer = page.locator('.zk-assistant-drawer')
  await expect(drawer.getByText('问数据', { exact: true }).first()).toBeVisible()
  await expect(drawer.getByText('回答只包含你有权查看的数据。')).toBeVisible()
  // 数据问答不列会话历史
  await expect(drawer.getByText('会话历史')).toHaveCount(0)
  const examples = drawer.locator('[data-zk="ask-data-examples"] .zk-chip')
  await expect(examples).toHaveCount(3)
  const text = (await examples.first().innerText()).trim()
  await examples.first().click()
  const input = drawer.locator('textarea')
  await expect(input).toHaveValue(text)
  expect(backend.callsOf('crm.assistant.chat')).toHaveLength(0)

  await input.fill('各行业有多少客户')
  await input.press('Enter')
  await expect(drawer.locator('[data-zk="answer-table"] table')).toBeVisible()
  await expect(drawer.locator('[data-zk="answer-table"]')).toContainText('制造业')
  await expect(drawer.getByText('统计数据')).toBeVisible()
  await expect(drawer.getByText('customer_aggregate')).toHaveCount(0)
  const calls = backend.callsOf('crm.assistant.chat')
  expect(calls).toHaveLength(1)
  expect(calls[0]?.args).toMatchObject({ message: '各行业有多少客户', mode: 'data' })
  expect(backend.callsOf('crm.assistant.conversation.list')).toHaveLength(0)
})

test('问数据：AI 未配置时提示联系平台管理员，不能提问 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  backend.on('crm.assistant.status', () => ({ configured: false }))
  backend.on('crm.assistant.chat', () => ({}))
  await loginAs('admin')
  await page.goto('/a/crm')
  await page.locator('[data-action="ask-data"]').click()
  const drawer = page.locator('.zk-assistant-drawer')
  await expect(drawer.getByText('AI 助手尚未配置')).toBeVisible()
  await expect(drawer.getByText('请联系平台管理员配置 AI 模型服务后再使用。')).toBeVisible()
  await expect(drawer.locator('textarea')).toHaveCount(0)
  expect(backend.callsOf('crm.assistant.chat')).toHaveLength(0)
})

test('问数据：没有助手能力（未启用 AI）时不显示入口 @mock', async ({ page, crm: _crm, loginAs }) => {
  await loginAs('admin')
  await page.goto('/a/crm')
  await page.waitForLoadState('networkidle')
  await expect(page.locator('[data-action="ask-data"]')).toHaveCount(0)
})

test('站点设置：企业分词词典每行一个词，保存为词表 @mock', async ({ page, backend, loginAs }) => {
  let saved: unknown
  backend.on('platform.settings.get', () => ({ settings: { 'search.custom_words': ['智链云'] } }))
  backend.on('platform.settings.update', (a) => {
    saved = a
    return {}
  })
  await loginAs('admin')
  await page.goto('/admin/settings')
  await expect(page.getByText('企业分词词典')).toBeVisible()
  await page.getByRole('button', { name: /编辑 企业分词词典/ }).click()
  const box = page.locator('[data-zk="word-list"]')
  await expect(box).toHaveValue('智链云')
  await box.fill('智链云\n含 空格')
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /保\s*存/ })
    .click()
  await expect(page.getByText('每行一个词，每个词不超过 32 个字符、不含空格')).toBeVisible()
  await box.fill('智链云\n华东大区\n智链云')
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /保\s*存/ })
    .click()
  await expect.poll(() => saved).toMatchObject({ key: 'search.custom_words', value: ['智链云', '华东大区'] })
})
