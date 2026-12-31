// 应用搭建助手走查的回归用例（真实后端 + fakellm，第 14.3、14.5.3、14.6 节）：
//   ① 回到向导 ② 时打开已有会话，不重复发出首轮需求；
//   ② 变更清单的标题不被挤掉，资源标识不压在标签上；
//   ③ 新会话首轮被 "停止" 后照常继续对话（不报 "会话不存在"），并显示 "已停止接收"；
//   ④ 预览关系图双击对象转到该对象的表单预览；
//   ⑤ 生成示例数据后数据计数随任务结束更新（不需要刷新页面）；
//   ⑥ 390 宽时向导 ② 为单列，草稿变更不盖住对话。

import type { Browser, Page } from '@playwright/test'
import { ConfirmPanel, LoginPage } from '../../pages/index.ts'
import type { FakeLLMScript } from '../../support/fakes.ts'
import { FAKELLM_API_KEY } from '../../support/global-setup.ts'
import { expect, Session, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

const OBJECT = `apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: trip, title: 出差申请}
spec:
  titleField: reason
  schema:
    type: object
    required: [reason]
    properties:
      reason: {type: string, title: 事由}
      days: {type: integer, title: 天数, minimum: 1}
`
const ROLE = `apiVersion: zeokeel.com/v1
kind: Role
metadata: {name: traveler, title: 出差人}
spec:
  permissions:
    - objects: [trip]
      actions: [read, create, update]
      rows:
        - scope: owner
`
const FORM = `apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: trip_form, title: 出差申请表单}
spec:
  object: trip
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: '#/properties/reason'}
      - {type: Control, scope: '#/properties/days'}
`
const TABLE = `apiVersion: zeokeel.com/v1
kind: View
metadata: {name: trip_table_with_a_rather_long_name, title: 出差申请列表}
spec:
  object: trip
  type: table
  table:
    columns: [reason, days]
`
const NAV = `apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - {view: trip_table_with_a_rather_long_name}
`
const up = (kind: string, name: string, yaml: string) => ({ op: 'upsert', kind, name, yaml })

const SCRIPT: FakeLLMScript = {
  cases: [
    {
      name: 'walk-trip',
      match: '出差管理系统',
      turns: [
        {
          text: '根据你的描述生成应用。',
          toolCalls: [
            {
              name: 'propose_changes',
              arguments: {
                summary: '新增出差申请对象、表单、列表、出差人角色与导航',
                final: true,
                changes: [
                  up('Object', 'trip', OBJECT),
                  up('Form', 'trip_form', FORM),
                  up('View', 'trip_table_with_a_rather_long_name', TABLE),
                  up('Role', 'traveler', ROLE),
                  up('Navigation', 'main', NAV),
                ],
              },
            },
          ],
        },
        { text: '提议已生成，请确认。' },
      ],
    },
    // 首轮被停止：回复前等待，期间界面点 "停止"；服务端继续执行并保存本轮（第 14.5.3 节）
    {
      name: 'walk-stop',
      match: '停止走查',
      turns: [{ delayMs: 4000, text: '后台完成的回复' }, { text: '第二轮回复' }],
    },
  ],
}

async function fakellm(path: string, init?: RequestInit): Promise<Response> {
  const base = process.env.ZEOKEEL_E2E_FAKELLM_URL
  if (!base) throw new Error('未启动 fakellm')
  return fetch(`${base}${path}`, init)
}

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

async function loginPage(browser: Browser, baseURL: string, viewport?: { width: number; height: number }) {
  const ctx = await browser.newContext({ baseURL, locale: 'zh-CN', ...(viewport ? { viewport } : {}) })
  const page = await ctx.newPage()
  return { ctx, page }
}

function noOverlap(a: { x: number; width: number } | null, b: { x: number } | null): boolean {
  return !!a && !!b && a.x + a.width <= b.x + 1
}

let key = ''

test.describe
  .serial('应用搭建助手走查回归', () => {
    test.beforeAll(async ({ baseURL }) => {
      test.skip(!process.env.ZEOKEEL_E2E_FAKELLM_URL, '没有 fakellm（需要 globalSetup 启动的部署）')
      const admin = await Session.login(baseURL ?? '', adminUser, adminPass)
      try {
        const settings: Record<string, unknown> = {
          'assistant.provider': 'openai_compatible',
          'assistant.base_url': `${process.env.ZEOKEEL_E2E_FAKELLM_URL}/v1`,
          'assistant.api_key': FAKELLM_API_KEY,
          'assistant.model': 'fakellm',
        }
        for (const [k, value] of Object.entries(settings)) {
          await retryRateLimited(() => admin.confirmAndCall('platform.settings.update', { key: k, value }))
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
    })

    test('回到向导 ② 打开已有会话，不重复发出首轮需求；变更清单标题完整 @real', async ({ page, baseURL, browser }) => {
      test.setTimeout(180_000)
      await new LoginPage(page).goto('/new')
      await new LoginPage(page).login(adminUser, adminPass)
      key = `trip${Date.now().toString(36).slice(-5)}`
      const describe = page.locator('[data-zk="describe"]')
      await describe.getByLabel('需求描述').fill('我需要一个出差管理系统：员工提交出差申请')
      // 名称与标识收在 "应用名称与标识" 高级区里，展开后仍可自定义（ADR-555）
      await describe.locator('[data-zk="identity-advanced"] summary').click()
      await describe.getByLabel('应用名称').fill('出差管理')
      await describe.getByLabel('应用标识').fill(key)
      await describe.locator('[data-action="create"]').click()
      const confirm = page.getByRole('dialog', { name: '确认操作' })
      const generating = page.locator('[data-page="new-app"][data-step="1"]')
      await expect(confirm.or(generating)).toBeVisible({ timeout: 30_000 })
      if (await confirm.isVisible()) await new ConfirmPanel(page, confirm).approve()
      await expect(page.locator('[data-part="proposal"] [data-action="accept"]')).toBeVisible({ timeout: 120_000 })

      // 新的浏览器上下文（新标签页 / 重新登录，sessionStorage 为空）回到向导：打开已有会话，看得到原提议
      const other = await loginPage(browser, baseURL ?? '')
      try {
        await new LoginPage(other.page).goto(`/new?app=${key}`)
        await new LoginPage(other.page).login(adminUser, adminPass)
        await expect(other.page.locator('[data-part="proposal"]')).toBeVisible({ timeout: 30_000 })
      } finally {
        await other.ctx.close()
      }
      const owner = await Session.login(baseURL ?? '', adminUser, adminPass)
      try {
        const list = await owner.must(`${key}.assistant.conversation.list`)
        expect((list.items as unknown[]).length, '不应新建重复会话').toBe(1)
      } finally {
        await owner.dispose()
      }

      // 全部接受后，提议卡片与右侧草稿变更中每一行的标题都可见，资源标识不压在 "新增" 标签上
      const proposal = page.locator('[data-part="proposal"]').last()
      await proposal.locator('[data-action="accept"]').click()
      await expect(proposal.getByText(/已全部接受/)).toBeVisible({ timeout: 30_000 })
      const rows = page.locator('.zk-change-row')
      await expect(rows.first()).toBeVisible()
      for (const row of await rows.all()) {
        const title = await row.locator('.zk-change-title').boundingBox()
        expect(title?.width ?? 0, await row.innerText()).toBeGreaterThan(20)
        const ref = await row.locator('[data-zk="change-ref"]').boundingBox()
        const tag = await row.locator('[data-zk="status"]').first().boundingBox()
        expect(noOverlap(ref, tag), await row.innerText()).toBe(true)
      }
    })

    test('390 宽时向导 ② 为单列，草稿变更不盖住对话 @real', async ({ baseURL, browser }) => {
      const narrow = await loginPage(browser, baseURL ?? '', { width: 390, height: 844 })
      try {
        await new LoginPage(narrow.page).goto(`/new?app=${key}`)
        await new LoginPage(narrow.page).login(adminUser, adminPass)
        // 草稿已有效时向导停在预览：点步骤条回到 ②
        const step2 = narrow.page.locator('[data-page="new-app"][data-step="1"]')
        if (!(await step2.isVisible())) await narrow.page.getByText('AI 生成', { exact: true }).first().click()
        await expect(step2).toBeVisible()
        const cols = narrow.page.locator('.zk-build-columns > *')
        await expect(cols).toHaveCount(2)
        const chat = await cols.nth(0).boundingBox()
        const changes = await cols.nth(1).boundingBox()
        expect(chat?.width ?? 0).toBeGreaterThan(300)
        expect((changes?.y ?? 0) >= (chat?.y ?? 0) + (chat?.height ?? 0) - 1, '草稿变更在对话下方').toBe(true)
      } finally {
        await narrow.ctx.close()
      }
    })

    test('预览关系图：只读，双击对象转到该对象的表单预览 @real', async ({ page }) => {
      await new LoginPage(page).goto(`/new?app=${key}`)
      await new LoginPage(page).login(adminUser, adminPass)
      const next = page.getByRole('button', { name: '下一步：预览' })
      if (await next.isVisible().catch(() => false)) await next.click()
      const preview = page.locator('[data-zk="draft-preview"]')
      await expect(preview).toBeVisible({ timeout: 30_000 })
      await expect(preview.getByText(/拖线/)).toHaveCount(0)
      const node = preview.locator('.react-flow__node').filter({ hasText: '出差申请' })
      await expect(node).toBeVisible()
      // 画布首次渲染后 fitView 调整视口：等节点位置稳定再双击（否则双击落在画布空白处）
      await expect
        .poll(async () => {
          const a = await node.boundingBox()
          await page.waitForTimeout(200)
          const b = await node.boundingBox()
          return !!a && !!b && a.x === b.x && a.y === b.y
        })
        .toBe(true)
      await node.dblclick()
      await expect(preview.getByRole('tab', { name: '表单预览', selected: true })).toBeVisible()
      await expect(preview.getByText('事由').first()).toBeVisible()
    })

    test('生成示例数据：任务结束后数据计数自动更新 @real', async ({ page }) => {
      test.setTimeout(120_000)
      await new LoginPage(page).goto(`/studio/${key}/test`)
      await new LoginPage(page).login(adminUser, adminPass)
      const panel = page.locator('[data-zk="testenv"]')
      await expect(panel).toHaveAttribute('data-status', 'ready', { timeout: 60_000 })
      await panel.locator('[data-action="seed"]').click()
      // 不刷新页面：任务结束后显示 20 条
      await expect(panel.getByText(/出差申请\s*20/)).toBeVisible({ timeout: 60_000 })
      await expect(panel.locator('[data-action="seed"]')).not.toHaveClass(/ant-btn-loading/)
    })

    test('新会话首轮被停止后照常继续对话，显示 "已停止接收" @real', async ({ page }) => {
      test.setTimeout(120_000)
      await new LoginPage(page).goto(`/studio/${key}/build`)
      await new LoginPage(page).login(adminUser, adminPass)
      await page.getByRole('button', { name: '新对话' }).click()
      const box = page.locator('[data-page="studio-build"] textarea')
      await box.fill('停止走查：第一条')
      await box.press('Enter')
      const stop = page.getByRole('button', { name: '停止' })
      await expect(stop).toBeVisible()
      // 立即停止：服务端在准备轮次前先发出会话 ID，客户端在首个事件前停止时等到这个事件再中止（ADR-481）
      await stop.click()
      await expect(page.locator('[data-zk="assistant-stopped"]')).toBeVisible()
      await expect(page.getByRole('button', { name: '发送' })).toBeVisible()
      // 等后台完成本轮（fakellm 等待 4 秒）后继续：不报 "会话不存在"，并补上后台完成的回复
      await page.waitForTimeout(5_000)
      await box.fill('停止走查：第二条')
      await box.press('Enter')
      await expect(page.getByText('第二轮回复')).toBeVisible({ timeout: 30_000 })
      await expect(page.getByText('会话不存在')).toHaveCount(0)
      await expect(page.getByText('后台完成的回复')).toBeVisible()
    })
  })

export type { Page }
