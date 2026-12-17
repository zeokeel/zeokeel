// 第六轮走查修复 fix4（ADR-369、ADR-370）：手机会话列表状态文字、审计能力 / 渠道名称、技能业务表单、
// 知识库整理中、手机版知识库与我的 MCP 连接、触屏窄屏跳转。员工 / 管理员、桌面 / 375、深色模式。
// ZEOKEEL_E2E_SHOTS_DIR 设置时保存截图（走查用）。
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { invalid } from '../../mock/backend.ts'
import { installKB, type MockKB, sampleKB } from '../../mock/kb.ts'
import { installMySkills } from '../../mock/mySkills.ts'
import { installPersonalMcp, seedPersonalMcp } from '../../mock/personalMcp.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
async function shot(page: Page, name: string) {
  if (!SHOTS) return
  mkdirSync(SHOTS, { recursive: true })
  await animationsSettled(page)
  await page.screenshot({ path: join(SHOTS, `fix4-${name}.png`) })
}

const noOverflow = async (page: Page) => {
  const o = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(o).toBeLessThanOrEqual(1)
}

test('B7 手机会话列表：任务状态显示业务文字，不露出状态码（深色 375） @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const at = '2026-12-16T08:00:00Z'
  backend.on('platform.assistant.conversation.list', () => ({
    items: [
      {
        id: 'c1',
        title: '整理报销单',
        titleSource: 'auto',
        createdAt: at,
        updatedAt: at,
        lastTask: { id: 't1', state: 'waiting_user', goal: '整理报销单' },
      },
      {
        id: 'c2',
        title: '新建客户',
        titleSource: 'auto',
        createdAt: at,
        updatedAt: at,
        lastTask: { id: 't2', state: 'waiting_approval', goal: '新建客户' },
      },
      {
        id: 'c3',
        title: '周报',
        titleSource: 'auto',
        createdAt: at,
        updatedAt: at,
        lastTask: { id: 't3', state: 'running', goal: '周报' },
      },
    ],
  }))
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant')
  const rows = page.locator('[data-zk="m-assistant-conversation"]')
  await expect(rows).toHaveCount(3)
  await expect(rows.nth(0)).toContainText('等你回答')
  await expect(rows.nth(1)).toContainText('等你确认')
  const body = page.locator('body')
  await expect(body).not.toContainText('waiting_user')
  await expect(body).not.toContainText('waiting_approval')
  await expect(body).not.toContainText(/\brunning\b/)
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await noOverflow(page)
  await shot(page, '01-m-conversations-dark-375')
})

test('B9 审计：未收录的能力显示通用业务说法，渠道显示中文 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  const row = (id: string, channel: string, capabilityId: string) => ({
    id,
    at: '2026-12-16T01:00:00Z',
    userId: null,
    clientId: 'agent:0193a5c0-0000-7000-8000-00000000e001',
    channel,
    capabilityId,
    outcome: 'ok',
    durationMs: 20,
  })
  backend.on('platform.audit.query', () => ({
    items: [
      row('a1', 'agent', 'platform.assistant.file.write'),
      row('a2', 'wechat', 'platform.assistant.wechat.message'),
      row('a3', 'cli', 'platform.foo.bar.export'),
      row('a4', 'weird.channel', 'crm.opportunity.zzz'),
    ],
  }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/audit')
  const body = page.locator('.ant-table-tbody')
  await expect(body).toContainText('微信收发消息')
  await expect(body).toContainText('微信')
  await expect(body).toContainText('命令行')
  await expect(body).toContainText('平台的导出操作')
  await expect(body).toContainText('其他渠道')
  for (const raw of [
    'platform.assistant.file.write',
    'platform.assistant.wechat.message',
    'platform.foo.bar.export',
    'crm.opportunity.zzz',
    'weird.channel',
  ])
    await expect(body).not.toContainText(raw)
  await expect(body).not.toContainText(/\bwechat\b/)
  await shot(page, '02-admin-audit')
})

test('U6 管理员用业务表单新建技能：不需要写 YAML，API 组自动适配 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  installMySkills(backend)
  const created: Array<Record<string, unknown>> = []
  backend.on('platform.skill.create', (a) => {
    const spec = String(a.spec ?? '')
    if (!spec.startsWith('apiVersion: zeokeel.local/v1'))
      throw invalid('定义不正确', [
        {
          field: 'spec',
          reason: 'invalid',
          message: 'spec.apiVersion 必须是 zeokeel.local/v1（本部署的 dsl.api_group 为 zeokeel.local；不得硬编码组名）',
        },
      ])
    created.push(a)
    return { id: 'sk1', name: a.name, version: 1, title: '合同审核', scopeLevel: 'platform', enabled: true }
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/skills')
  await expect(page.locator('h1, .ant-typography').filter({ hasText: '技能' }).first()).toBeVisible()
  await expect(page.locator('body')).not.toContainText(/\bSkill\b/)
  await page.locator('[data-action="create-skill"]').click()
  const form = page.locator('[data-zk="skill-form"]')
  await expect(form).toHaveAttribute('data-mode', 'basic')
  await expect(form).not.toContainText('YAML 定义')
  // 必填校验
  await page.locator('[data-action="skill-save"]').click()
  await expect(form).toContainText('请填写技能名称')
  await form.locator('[data-zk="skill-title-input"]').fill('合同审核')
  await form.locator('[data-zk="skill-when-input"]').fill('员工要求审核合同时')
  await form.locator('[data-zk="skill-prompt-input"]').fill('1. 逐条检查付款条款\n2. 列出风险')
  await shot(page, '03-admin-skill-form')
  await page.locator('[data-action="skill-save"]').click()
  await expect(page.locator('.ant-message')).toContainText('已创建')
  expect(created).toHaveLength(1)
  expect(String(created[0]?.spec)).toContain('title: "合同审核"')
})

test('B14 知识库整理中：页面区显示 "正在整理…"，横幅只说一次 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const at = new Date().toISOString()
  const kb: MockKB = {
    id: '0193a5c0-0000-7000-8000-00000000ab01',
    name: '销售手册',
    description: '',
    admins: [],
    grants: [{ type: 'user', id: crm.users.sales1.id }],
    pages: [],
    sources: [],
    compiles: [
      {
        id: 'cp1',
        mode: 'incremental',
        status: 'running',
        requestedBy: '',
        sourceIds: [],
        summary: '',
        changes: [],
        log: [{ at, text: '更新总览页（index）' }],
        createdAt: at,
      },
    ],
    createdAt: at,
  }
  installKB(backend, { kbs: [kb] })
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto(`/assistant/knowledge/${kb.id}`)
  await expect(page.locator('[data-zk="kb-pages-compiling"]')).toBeVisible()
  await expect(page.locator('body')).not.toContainText('导入第一份资料')
  await shot(page, '04-kb-compiling-employee')
  // 管理员：横幅只说一次 "正在整理"，不露出 index
  await loginAs('admin')
  await page.goto(`/assistant/knowledge/${kb.id}`)
  await expect(page.locator('[data-zk="kb-pages-compiling"]')).toBeVisible()
  const banner = page.locator('[data-zk="kb-compile-running"]')
  await expect(banner).toContainText('总览页')
  await expect(banner).not.toContainText('index')
  expect(((await banner.textContent()) ?? '').split('正在整理').length - 1).toBe(1)
  await shot(page, '05-kb-compiling-admin')
})

test('U14 手机：我的 → 知识库（只读浏览）与我的 MCP 连接（启用 / 停用）；桌面地址跳到手机版 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const sample = sampleKB([crm.users.manager.id], [{ type: 'user', id: crm.users.sales1.id }])
  installKB(backend, { kbs: [sample] })
  const mcp = installPersonalMcp(backend)
  seedPersonalMcp(mcp, crm.users.sales1.id)
  seedPersonalMcp(mcp, crm.users.sales1.id, {
    title: '坏掉的连接',
    url: 'http://down.local/mcp',
    tools: [],
    lastError: '地址无法访问',
  })
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/me')
  await page.getByText('知识库', { exact: true }).click()
  await expect(page).toHaveURL(/\/m\/assistant\/knowledge$/)
  await expect(page.locator('[data-zk="m-kb-item"]')).toHaveCount(1)
  await shot(page, '05-m-kb-list')
  await page.locator('[data-zk="m-kb-item"]').click()
  const article = page.locator('[data-zk="m-kb-article"]')
  await expect(article).toBeVisible()
  await article.getByRole('link', { name: '标准报价' }).click()
  await expect(page).toHaveURL(/\/m\/assistant\/knowledge\/.+page=/)
  await expect(article).toContainText('标准版')
  await noOverflow(page)
  await shot(page, '06-m-kb-page')

  await page.goto('/m/me')
  await page.getByText('自定义连接', { exact: true }).click()
  await expect(page).toHaveURL(/\/m\/me\/mcp$/)
  await expect(page.locator('body')).toContainText('工单系统')
  await expect(page.locator('body')).not.toContainText('地址无法访问')
  await page.locator('[data-action="m-mcp-toggle"]').first().click()
  await expect.poll(() => mcp.servers[0]?.enabled).toBe(false)
  await noOverflow(page)
  await shot(page, '07-m-mcp')
})

test.describe('触屏窄屏：知识库桌面地址跳到手机版 @mock', () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 375, height: 812 } })
  test('打开 /assistant/knowledge 进入 /m/assistant/knowledge @mock', async ({
    page,
    context,
    backend,
    crm,
    loginAs,
  }) => {
    installKB(backend, { kbs: [sampleKB([crm.users.manager.id], [{ type: 'user', id: crm.users.sales1.id }])] })
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/assistant/knowledge')
    await expect(page).toHaveURL(/\/m\/assistant\/knowledge$/)
    await expect(page.locator('[data-zk="m-kb-list"]')).toBeVisible()
  })
})

for (const v of [
  { name: '桌面', width: 1440, height: 900, dark: false },
  { name: '深色 375', width: 375, height: 812, dark: true },
]) {
  test(`B10 记一件事（${v.name}）：字数与 "记住" 按钮不重叠 @mock`, async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context)
    if (v.dark) backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
    await page.setViewportSize({ width: v.width, height: v.height })
    await loginAs('sales1')
    await page.goto('/assistant/memory')
    await page.locator('[data-action="assistant-memory-add"]').click()
    await page.locator('[data-zk="assistant-memory-add-input"]').fill('我负责华东区的大客户，周报每周五下午发给王经理')
    const count = page.locator('[data-zk="assistant-memory-count"]').first()
    const save = page.locator('[data-action="assistant-memory-add-save"]')
    await expect(count).toBeVisible()
    const a = await count.boundingBox()
    const b = await save.boundingBox()
    expect(a && b).toBeTruthy()
    if (a && b) expect(a.x + a.width <= b.x || a.y + a.height <= b.y || b.y + b.height <= a.y).toBe(true)
    await noOverflow(page)
    await shot(page, `08-memory-add-${v.width}`)
  })
}
