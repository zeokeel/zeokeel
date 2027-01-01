// 真实部署的个人自定义 MCP 连接向导 + OAuth 授权 + 助理调用外部工具：
// 员工在「我的 MCP 连接」里添加一个需要 OAuth 的 MCP 服务（自动发现元数据与动态客户端注册），
// 在授权窗口人工点击允许，向导完成并创建连接，然后在对话中让真实模型调用外部 whoami 工具。
// 全程通过浏览器界面操作，外部服务是本地 fake MCP/OAuth（不联网）。
import type { Browser, BrowserContext, Page } from '@playwright/test'
import { startFakeMcp } from '../../support/fake-mcp-oauth.ts'
import { liveEnabled, liveUser, newConversation, sendMessage, waitTask } from '../../support/live.ts'
import { LoginPage } from '../../pages/index.ts'
import { expect, realTest as test } from '../../support/real.ts'

async function openContext(browser: Browser, baseURL: string): Promise<{ ctx: BrowserContext; page: Page }> {
  const ctx = await browser.newContext({ baseURL, locale: 'zh-CN', timezoneId: 'Asia/Shanghai', viewport: { width: 1440, height: 900 } })
  return { ctx, page: await ctx.newPage() }
}

test.describe.serial('真实部署：个人自定义 MCP 向导 + 每用户 OAuth + 助理调用', () => {
  let fake: Awaited<ReturnType<typeof startFakeMcp>>
  test.beforeAll(async () => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1（真实模型已配置的本地部署）')
    fake = await startFakeMcp()
  })
  test.afterAll(async () => {
    await fake?.close()
  })

  test('员工添加自定义 MCP → 人工授权 → 连接可用 → 助理 whoami 返回本人账号 @real', async ({ browser, baseURL }) => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1')
    const alice = liveUser('alice')
    test.skip(!alice || !baseURL, '缺少测试账号或 baseURL')
    if (!alice || !baseURL) return
    test.setTimeout(600_000)

    const suffix = Date.now().toString(36).slice(-5)
    const title = `个人 MCP ${suffix}`
    const { ctx, page } = await openContext(browser, baseURL)
    await new LoginPage(page).goto('/me/mcp-connections')
    await new LoginPage(page).login(alice.username, alice.password)
    await page.locator('[data-action="my-mcp-add"]').first().click()
    const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
    await expect(drawer).toBeVisible()
    await drawer.locator('[data-field="title"]').fill(title)
    await drawer.locator('[data-field="url"]').fill(fake.mcpUrl)
    await drawer.locator('[data-action="my-mcp-connect"]').click()
    await expect(drawer.locator('[data-zk="my-mcp-need-auth"]')).toBeVisible({ timeout: 30_000 })
    await expect(drawer.locator('[data-zk="my-mcp-need-auth"]')).toContainText('这个服务需要你登录授权')

    fake.setNextUser(alice.username)
    const popupP = page.waitForEvent('popup')
    await drawer.locator('[data-action="my-mcp-authorize"]').click()
    const popup = await popupP
    await expect(popup.getByRole('button', { name: '允许授权' })).toBeVisible({ timeout: 30_000 })
    await expect(popup.getByText(`授权账号：${alice.username}`)).toBeVisible()
    await popup.getByRole('button', { name: '允许授权' }).click()
    // 回调页完成后原页面轮询到授权成功；若回调页自动关闭，不强制 popup close 事件。
    const auth = drawer.locator('[data-zk="my-mcp-auth"]')
    await expect(auth).toHaveAttribute('data-phase', 'done', { timeout: 60_000 })
    await expect(auth).toContainText('已授权')
    await drawer.locator('[data-action="my-mcp-finish"]').click()

    const card = page.locator('[data-zk="my-mcp-server"]').filter({ hasText: title }).first()
    await expect(card).toBeVisible({ timeout: 30_000 })
    await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用', { timeout: 30_000 })

    await page.goto('/assistant')
    await newConversation(page)
    await sendMessage(page, `请调用我刚添加的外部服务 ${title}（中文名个人 MCP）的 whoami 工具，告诉我当前授权用户是谁。只回答用户名，不要提问。`)
    const reply = await waitTask(page, `whoami ${alice.username}`)
    expect(reply, `回复应体现授权账号 ${alice.username}：${reply}`).toContain(alice.username)
    expect(fake.calls.some((c) => c.name === 'whoami' && c.user === alice.username)).toBe(true)

    await ctx.close()
  })
})
