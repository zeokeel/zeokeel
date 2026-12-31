// MCP 接入入口（第 10.10.2 节，ADR-105）：个人设置 "连接 AI 助手"、平台管理 OAuth 客户端页的接入地址、
// 应用设置 "MCP 接入" 的本应用地址与阶段说明；地址取 platform.deployment.info 的 publicUrl，复制按钮写入剪贴板。
import type { Page } from '@playwright/test'
import { MOCK_PUBLIC_URL } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

/** 记录写入剪贴板的文本（无头浏览器的剪贴板权限因环境而异，直接替换 writeText）。 */
async function recordClipboard(page: Page) {
  await page.addInitScript(() => {
    const w = window as unknown as { __copied: string[] }
    w.__copied = []
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (s: string) => {
          w.__copied.push(s)
        },
      },
    })
  })
}

const copied = (page: Page) => page.evaluate(() => (window as unknown as { __copied: string[] }).__copied)

test('个人设置 → 连接 AI 助手：聚合地址可复制、配置示例、单独连接的端点 @mock', async ({ page, loginAs }) => {
  await recordClipboard(page)
  await loginAs('sales1')
  await page.goto('/me')
  await page.getByRole('link', { name: '在其他 AI 工具中使用' }).first().click()
  await expect(page).toHaveURL(/\/me\/mcp$/)

  const main = page.locator('[data-zk="mcp-aggregate"]')
  await expect(main.locator('[data-zk="mcp-url"]')).toHaveText(`${MOCK_PUBLIC_URL}/mcp`)
  await expect(page.getByText('一个地址即可访问你有权限的全部应用')).toBeVisible()
  await main.getByRole('button', { name: '复制' }).click()
  await expect(main.getByRole('button', { name: '已复制' })).toBeVisible()
  expect(await copied(page)).toEqual([`${MOCK_PUBLIC_URL}/mcp`])

  // 首屏业务说明；配置示例折叠在 "给技术人员" 中（ADR-236）
  await expect(page.locator('[data-zk="page-guide"]')).toContainText('不用外部 AI 助手可以忽略本页')
  await page.locator('[data-zk="for-tech"]').getByText('给技术人员').click()
  // 配置示例：标准 mcpServers 写法，命令行与令牌两种补充方式
  await expect(page.locator('[data-zk="mcp-config-json"]')).toContainText('"type": "http"')
  await page.getByRole('tab', { name: '命令行' }).click()
  await expect(page.locator('[data-zk="mcp-config-cli"]')).toContainText(
    `claude mcp add --transport http zeokeel ${MOCK_PUBLIC_URL}/mcp`,
  )
  await page.getByRole('tab', { name: '使用令牌' }).click()
  await expect(page.getByText('Authorization": "Bearer <你的令牌>')).toBeVisible()
  await expect(page.getByRole('link', { name: '创建 API 令牌' })).toHaveAttribute('href', '/me/api-tokens')

  // 单独连接：平台功能与有权访问的应用
  const rows = page.locator('[data-zk="mcp-endpoint"]')
  await expect(rows.filter({ hasText: '平台功能' })).toContainText(`${MOCK_PUBLIC_URL}/mcp/platform`)
  const crmRow = rows.filter({ hasText: '客户关系管理' })
  await expect(crmRow).toContainText(`${MOCK_PUBLIC_URL}/mcp/apps/crm`)
  await crmRow.getByRole('button', { name: '复制' }).click()
  await expect.poll(() => copied(page)).toContain(`${MOCK_PUBLIC_URL}/mcp/apps/crm`)
})

test('连接 AI 助手：按应用接入阶段标注，关闭的应用不列出 @mock', async ({ page, crm, loginAs }) => {
  crm.apps.push(
    { key: 'oa', name: '办公审批', status: 'active', mcpStage: 'off' },
    { key: 'hr', name: '人事管理', status: 'active', mcpStage: 'write_confirm' },
  )
  await loginAs('sales1')
  await page.goto('/me/mcp')
  const rows = page.locator('[data-zk="mcp-endpoint"]')
  await expect(rows.filter({ hasText: '客户关系管理' }).locator('[data-zk="mcp-stage"]')).toHaveText('只读')
  await expect(rows.filter({ hasText: '人事管理' }).locator('[data-zk="mcp-stage"]')).toHaveText('写入需确认')
  await expect(rows.filter({ hasText: '人事管理' })).toContainText(`${MOCK_PUBLIC_URL}/mcp/apps/hr`)
  await expect(rows.filter({ hasText: '办公审批' })).toHaveCount(0)
  await expect(page.getByText(`${MOCK_PUBLIC_URL}/mcp/apps/oa`)).toHaveCount(0)
})

test('平台管理 → OAuth 客户端：页首显示 AI 客户端接入地址与访问策略说明 @mock', async ({ page, backend, loginAs }) => {
  await recordClipboard(page)
  backend.on('platform.oauth.client.list', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/admin/oauth-clients')
  const card = page.locator('[data-zk="mcp-admin"]')
  await expect(card).toContainText('AI 客户端接入地址')
  await expect(card.locator('[data-zk="mcp-aggregate"] [data-zk="mcp-url"]')).toHaveText(`${MOCK_PUBLIC_URL}/mcp`)
  await expect(card).toContainText('访问策略')
  await card.locator('[data-zk="mcp-aggregate"]').getByRole('button', { name: '复制' }).click()
  expect(await copied(page)).toEqual([`${MOCK_PUBLIC_URL}/mcp`])
  await card.getByRole('link', { name: '个人接入指引' }).click()
  await expect(page).toHaveURL(/\/me\/mcp$/)
})

test('应用设置 → MCP 接入：本应用地址、测试版地址与阶段说明 @mock', async ({ page, crm, loginAs }) => {
  await recordClipboard(page)
  const app = crm.apps.find((a) => a.key === 'crm')
  if (app) app.testEnvStatus = 'ready'
  await loginAs('admin')
  await page.goto('/studio/crm/settings')
  await page.locator('[data-zk="app-settings-more"] summary').click()
  const eps = page.locator('[data-zk="mcp-app-endpoints"]')
  await expect(eps.locator('[data-zk="mcp-app-url"] [data-zk="mcp-url"]')).toHaveText(`${MOCK_PUBLIC_URL}/mcp/apps/crm`)
  await expect(eps.locator('[data-zk="mcp-app-test-url"] [data-zk="mcp-url"]')).toHaveText(
    `${MOCK_PUBLIC_URL}/mcp/apps/crm/test`,
  )
  await expect(page.locator('[data-zk="mcp-stage-desc"]')).toHaveText('AI 只能查询本应用的数据，不能新增或修改。')
  await expect(page.getByText('该应用不会出现在聚合地址中')).toHaveCount(0)
  await eps.locator('[data-zk="mcp-app-test-url"]').getByRole('button', { name: '复制' }).click()
  expect(await copied(page)).toEqual([`${MOCK_PUBLIC_URL}/mcp/apps/crm/test`])
})

test('应用设置：接入阶段为关闭时提示不会出现在聚合地址中 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.dsl.get', () => ({
    id: 'dsv_off',
    versionNo: 1,
    status: 'published',
    content: {
      resources: [
        {
          apiVersion: 'zeokeel.com/v1',
          kind: 'Application',
          metadata: { name: 'crm', title: '客户关系管理' },
          spec: { mcp: { stage: 'off' } },
        },
      ],
    },
  }))
  await loginAs('admin')
  await page.goto('/studio/crm/settings')
  await page.locator('[data-zk="app-settings-more"] summary').click()
  await expect(page.getByText('该应用不会出现在聚合地址中')).toBeVisible()
  await expect(page.locator('[data-zk="mcp-app-test-url"]')).toHaveCount(0)
})

test('应用设置：默认只展开基本信息，公司、集成与 MCP 等收进 "更多设置" @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  backend.on('crm.secret.list', () => ({ items: [] }))
  backend.on('crm.inbound.list', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/studio/crm/settings')
  const more = page.locator('[data-zk="app-settings-more"]')
  await expect(more).toBeVisible()
  await expect(more).toHaveJSProperty('open', false)
  await expect(page.locator('[data-zk="mcp-app-endpoints"]')).toBeHidden()
  await expect(page.locator('[data-zk="settings-subpages"]')).toBeHidden()
  await more.locator('summary').click()
  await expect(more).toHaveJSProperty('open', true)
  await expect(page.locator('[data-zk="mcp-app-endpoints"]')).toBeVisible()
  await expect(page.locator('[data-zk="settings-subpages"]')).toBeVisible()
})
