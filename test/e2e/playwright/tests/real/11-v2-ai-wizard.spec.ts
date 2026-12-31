// 第 17.3 节 e2e 10 的界面部分（真实后端 + fakellm）：构建者在 /new 描述需求 → 向导创建应用（stage: draft）→
// 假模型返回提议 → 全部接受 → 进入预览，四个预览标签可见。能力层的完整路径（追问、自动修复、测试版、发布）在
// Go 端到端 test/e2e/v2_e2e10_ai_build_test.go 中断言。
//
// 模型接入：globalSetup 启动 fakellm（support/fakes.ts）并开启 assistant.enabled（出站默认允许回环地址，ADR-027）；
// 本用例经 platform.settings.update 把模型接入参数指向它，并下发本用例的脚本。

import type { Page } from '@playwright/test'
import { ConfirmPanel, LoginPage } from '../../pages/index.ts'
import type { FakeLLMRequest, FakeLLMScript } from '../../support/fakes.ts'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, Session, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

const REQUIREMENT = '我需要一个请假管理系统：员工提交请假申请，填写事由、天数与开始日期'

const LEAVE_OBJECT = `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: leave_request, title: 请假申请}
spec:
  titleField: reason
  schema:
    type: object
    required: [reason]
    properties:
      reason: {type: string, title: 事由}
      days: {type: integer, title: 天数, minimum: 1}
      start_date: {type: string, format: date, title: 开始日期}
`

const EMPLOYEE_ROLE = `apiVersion: zeokeel.com/v1
kind: Role
metadata: {name: employee, title: 员工}
spec:
  permissions:
    - objects: [leave_request]
      actions: [read, create, update]
      rows:
        - scope: owner
`

const LEAVE_FORM = `apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: leave_request_default, title: 请假申请表单}
spec:
  object: leave_request
  purpose: [create, edit]
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/reason"}
      - {type: Control, scope: "#/properties/days"}
      - {type: Control, scope: "#/properties/start_date"}
`

const LEAVE_TABLE = `apiVersion: zeokeel.com/v1
kind: View
metadata: {name: leave_request_table, title: 请假申请列表}
spec:
  object: leave_request
  type: table
  table:
    columns: [reason, days, start_date]
`

const NAVIGATION = `apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - {view: leave_request_table}
`

/**
 * 首轮：一次给出完整应用的提议（对象、表单、table 视图、非 admin 角色、导航，第 14.4 节 "完整应用"）并带
 * final: true；随后以文本结束本轮。新建应用不完整时平台会自动续写（第 14.3.2 节、ADR-035），脚本只有两轮，
 * 因此提议必须完整，否则续写时脚本用完、本轮以模型错误结束。
 */
const SCRIPT: FakeLLMScript = {
  cases: [
    {
      name: 'wizard-leave',
      match: '请假管理系统',
      turns: [
        {
          text: '根据你的描述生成应用。',
          toolCalls: [
            {
              name: 'propose_changes',
              arguments: {
                summary: '新增请假申请对象、表单、列表、员工角色与导航',
                final: true,
                changes: [
                  { op: 'upsert', kind: 'Object', name: 'leave_request', yaml: LEAVE_OBJECT },
                  { op: 'upsert', kind: 'Form', name: 'leave_request_default', yaml: LEAVE_FORM },
                  { op: 'upsert', kind: 'View', name: 'leave_request_table', yaml: LEAVE_TABLE },
                  { op: 'upsert', kind: 'Role', name: 'employee', yaml: EMPLOYEE_ROLE },
                  { op: 'upsert', kind: 'Navigation', name: 'main', yaml: NAVIGATION },
                ],
              },
            },
          ],
        },
        { text: '提议已生成，请在右侧确认。' },
      ],
    },
  ],
}

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

/** 收集未捕获异常与控制台错误（第 17.3 节 e2e 9 的同一标准）。 */
function watchErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  // 浏览器对非 2xx 响应打印的 "Failed to load resource" 不算脚本错误（新应用还没有草稿、测试环境时按设计返回 404）。
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  return errors
}

/**
 * 写调用限流（第 8.12 节：每用户写 5 次/秒，突发 2 倍）：连续设置多个键、每个都要确认时会超限；
 * 确认执行时被限流的调用不带 retryAfterMs，统一退避 1 秒后重试。
 */
async function retryRateLimited<T>(fn: () => Promise<T>): Promise<T> {
  for (let i = 0; ; i++) {
    try {
      return await fn()
    } catch (e) {
      if (!String(e).includes('rate_limited') || i >= 20) throw e
      await new Promise((r) => setTimeout(r, 1_000))
    }
  }
}

test('e2e 10：/new 描述需求 → 假模型提议 → 全部接受 → 预览 @real', async ({ page, baseURL }) => {
  test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
  test.setTimeout(180_000)

  // 模型接入参数指向 fakellm（平台管理员，人工确认），下发脚本。
  const admin = await Session.login(baseURL ?? '', adminUser, adminPass)
  try {
    const settings: Record<string, unknown> = {
      'assistant.provider': 'openai_compatible',
      'assistant.base_url': `${process.env.ZEOKEEL_E2E_FAKELLM_URL}/v1`,
      'assistant.api_key': FAKELLM_API_KEY,
      'assistant.model': 'fakellm',
    }
    for (const [key, value] of Object.entries(settings)) {
      await retryRateLimited(() => admin.confirmAndCall('platform.settings.update', { key, value }))
    }
    await expect
      .poll(async () => (await admin.call('platform.assistant.status')).body.configured, { timeout: 30_000 })
      .toBe(true)
  } finally {
    await admin.dispose()
  }
  await fakellm('/_fakellm/reset', { method: 'POST' })
  const set = await fakellm('/_fakellm/script', { method: 'POST', body: JSON.stringify(SCRIPT) })
  expect(set.status, await set.text()).toBe(204)

  const errors = watchErrors(page)
  await new LoginPage(page).goto('/new')
  await new LoginPage(page).login(adminUser, adminPass)
  await expect(page).toHaveURL(/\/new$/)

  // ① 描述需求（配置了模型时显示需求描述框）→ 开始构建（新建应用需人工确认时在对话框中确认）。
  const key = `leave${Date.now().toString(36).slice(-5)}`
  const describe = page.locator('[data-zk="describe"]')
  await describe.getByLabel('需求描述').fill(REQUIREMENT)
  // 名称与标识收在 "应用名称与标识" 高级区里，展开后仍可自定义（ADR-555）
  await describe.locator('[data-zk="identity-advanced"] summary').click()
  await describe.getByLabel('应用名称').fill('请假管理')
  await describe.getByLabel('应用标识').fill(key)
  await describe.locator('[data-action="create"]').click()
  const confirm = page.getByRole('dialog', { name: '确认操作' })
  const generating = page.locator('[data-page="new-app"][data-step="1"]')
  await expect(confirm.or(generating)).toBeVisible({ timeout: 30_000 })
  if (await confirm.isVisible()) await new ConfirmPanel(page, confirm).approve()

  // ② AI 生成：向导自动发出首轮消息；提议出现后 "全部接受"。
  await expect(page).toHaveURL(new RegExp(`[?&]app=${key}`), { timeout: 120_000 })
  await expect(generating).toBeVisible()
  const proposal = page.locator('[data-part="proposal"]').last()
  const accept = proposal.locator('[data-action="accept"]')
  await expect(accept).toBeVisible({ timeout: 60_000 })
  await expect(accept).toHaveText(/全部接受/)
  await accept.click()
  await expect(proposal.getByText(/已全部接受/)).toBeVisible({ timeout: 30_000 })

  // 草稿包含提议的资源（界面以 after 调用 draft.save）。
  const owner = await Session.login(baseURL ?? '', adminUser, adminPass)
  try {
    await expect
      .poll(async () => String((await owner.call(`${key}.dsl.draft.get`)).body.source ?? ''), { timeout: 30_000 })
      .toContain('leave_request')
  } finally {
    await owner.dispose()
  }

  // ③ 预览：四个预览标签可见。
  const next = page.getByRole('button', { name: '下一步：预览' })
  await expect(next).toBeEnabled({ timeout: 30_000 })
  await next.click()
  await expect(page.locator('[data-page="new-app"][data-step="2"]')).toBeVisible()
  const tabs = page.locator('[data-zk="draft-preview"]')
  for (const name of ['对象关系图', '表单预览', '列表预览', '流程图']) {
    await expect(tabs.getByRole('tab', { name })).toBeVisible()
  }
  await expect(tabs.getByText('请假申请').first()).toBeVisible()

  // fakellm 收到的请求都命中脚本（未命中、脚本用完时 error 非空）。
  const reqs = (await (await fakellm('/_fakellm/requests')).json()) as FakeLLMRequest[] | null
  expect(reqs?.length ?? 0).toBeGreaterThan(0)
  expect((reqs ?? []).flatMap((r) => (r.error ? [r.error] : []))).toEqual([])

  expect(errors, errors.join('\n')).toEqual([])
})
