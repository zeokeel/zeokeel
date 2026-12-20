// 内置推荐连接（ADR-497）：Notion、腾讯文档、Linear 默认对所有员工显示在 "自定义连接" 里；
// 点 "连接" → 向导已填好名称和地址 → 去授权（新窗口）→ 完成 → 这条推荐不再显示。
import { installPersonalMcp } from '../../mock/personalMcp.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('推荐连接：一键连接 Notion，授权完成后不再推荐 @mock', async ({ page, backend, loginAs }) => {
  const m = installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/connectors')
  const presets = page.locator('[data-zk="my-mcp-presets"]')
  await expect(presets.locator('[data-zk="my-mcp-preset"]')).toHaveCount(3)
  await expect(presets).toContainText('Notion')
  await expect(presets).toContainText('腾讯文档')
  await expect(presets).toContainText('Linear')

  await presets.locator('[data-action="my-mcp-preset-connect"][data-key="notion"]').click()
  const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
  await expect(drawer.locator('[data-field="title"]')).toHaveValue('Notion')
  await expect(drawer.locator('[data-field="url"]')).toHaveValue('https://mcp.notion.com/mcp')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-need-auth"]')).toBeVisible()
  const popupP = page.waitForEvent('popup')
  await drawer.locator('[data-action="my-mcp-authorize"]').click()
  const popup = await popupP
  await popup.waitForEvent('close', { timeout: 15_000 })
  await expect(drawer.locator('[data-zk="my-mcp-auth"]')).toHaveAttribute('data-phase', 'done')
  await drawer.locator('[data-action="my-mcp-finish"]').click()

  await expect(page.locator('[data-zk="my-mcp-server"]')).toHaveCount(1)
  expect(m.servers.map((s) => s.url)).toEqual(['https://mcp.notion.com/mcp'])
  await expect(presets.locator('[data-zk="my-mcp-preset"]')).toHaveCount(2)
  await expect(presets).not.toContainText('Notion')
})

test('管理员关闭个人连接时不显示推荐连接 @mock', async ({ page, backend, loginAs }) => {
  const m = installPersonalMcp(backend)
  m.allowed = false
  await loginAs('sales1')
  await page.goto('/me/connectors')
  await expect(page.locator('[data-zk="my-mcp-admin-off"]')).toBeVisible()
  await expect(page.locator('[data-zk="my-mcp-presets"]')).toHaveCount(0)
})
