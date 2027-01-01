// 真实模型 + 管理员集成 MCP + 每个用户自己 OAuth 授权（本地/手动）：
// 管理员在「外部服务」页登记一个 OAuth2（每用户授权）的 MCP 服务并同步/批准工具；管理员与两个员工分别在
// 「我的连接」页点击授权（浏览器跳到测试授权页、人工点击允许），再由助理在对话中调用外部工具；
// 断言两个员工拿到的是各自授权的外部账号（隔离），且调用记录确实来自各自令牌。
import type { Browser, BrowserContext, Page } from '@playwright/test'
import { ConfirmPanel, LoginPage } from '../../pages/index.ts'
import { startFakeMcp } from '../../support/fake-mcp-oauth.ts'
import { liveEnabled, liveUser, newConversation, sendMessage, waitTask } from '../../support/live.ts'
import { expect, pickOption, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

async function openContext(browser: Browser, baseURL: string): Promise<{ ctx: BrowserContext; page: Page }> {
  const ctx = await browser.newContext({ baseURL, locale: 'zh-CN', timezoneId: 'Asia/Shanghai', viewport: { width: 1440, height: 900 } })
  return { ctx, page: await ctx.newPage() }
}

async function login(page: Page, username: string, password: string, next: string): Promise<void> {
  await new LoginPage(page).goto(next)
  await new LoginPage(page).login(username, password)
}

/** 平台全局“确认操作”对话框（高风险管理操作）。 */
async function approveConfirm(page: Page): Promise<void> {
  const dialog = page.getByRole('dialog').filter({ hasText: '确认操作' })
  await expect(dialog).toBeVisible({ timeout: 30_000 })
  await new ConfirmPanel(page, dialog).approve()
  await expect(dialog).toBeHidden({ timeout: 30_000 })
}

async function connectService(page: Page, title: string, fake: Awaited<ReturnType<typeof startFakeMcp>>, user: string): Promise<void> {
  await page.goto('/me/connections')
  const row = page.locator('tr').filter({ hasText: title }).first()
  await expect(row).toBeVisible({ timeout: 30_000 })
  fake.setNextUser(user)
  await row.locator('[data-action="connection-connect"]').click()
  await page.waitForURL(`${fake.base}/authorize**`, { timeout: 30_000 })
  await expect(page.getByRole('button', { name: '允许授权' })).toBeVisible()
  await expect(page.getByText(`授权账号：${user}`)).toBeVisible()
  await page.getByRole('button', { name: '允许授权' }).click()
  await page.waitForURL(/\/me\/connections\?.*connected=/, { timeout: 30_000 })
  await expect(page.locator('[data-zk="connection-done"]')).toBeVisible({ timeout: 30_000 })
}

test.describe.serial('真实模型：管理员集成 MCP + 用户各自 OAuth 授权', () => {
  let fake: Awaited<ReturnType<typeof startFakeMcp>>
  test.beforeAll(async () => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1（真实模型已配置的本地部署）')
    fake = await startFakeMcp()
  })
  test.afterAll(async () => {
    await fake?.close()
  })

  test('登记 → 同步批准 → 管理员与员工各自授权 → 助理调用外部工具身份隔离 @real', async ({ browser, baseURL }) => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1')
    const alice = liveUser('alice')
    const bob = liveUser('bob')
    test.skip(!alice || !bob || !baseURL, '缺少测试账号或 baseURL')
    if (!alice || !bob || !baseURL) return
    test.setTimeout(900_000)

    const suffix = Date.now().toString(36).slice(-5)
    const prefix = `ev${suffix}`
    const title = `Eval MCP ${suffix}`

    const admin = await openContext(browser, baseURL)
    await login(admin.page, adminUser, adminPass, '/admin/federation')
    await expect(admin.page).toHaveURL(/\/admin\/federation$/)

    // 登记 OAuth2（每用户授权）MCP 服务
    await admin.page.getByRole('button', { name: '登记服务' }).first().click()
    const dlg = admin.page.getByRole('dialog').filter({ hasText: '登记服务' })
    await expect(dlg).toBeVisible()
    await dlg.getByLabel('命名空间前缀').fill(prefix)
    await dlg.getByLabel('名称', { exact: true }).fill(title)
    await dlg.getByLabel('地址', { exact: true }).fill(fake.mcpUrl)
    await dlg.getByLabel('认证').click()
    await pickOption(admin.page, 'OAuth 2.0（每用户授权）')
    await dlg.getByLabel('授权端点').fill(`${fake.base}/authorize`)
    await dlg.getByLabel('令牌端点').fill(`${fake.base}/token`)
    await dlg.getByLabel('客户端 ID').fill('eval-client')
    await dlg.getByLabel('客户端密钥（只写，留空不修改）').fill('eval-secret')
    await dlg.getByRole('button', { name: /创\s*建/ }).click()
    await approveConfirm(admin.page)
    await expect(dlg).toBeHidden({ timeout: 30_000 })
    await expect(admin.page.getByRole('button', { name: title })).toBeVisible({ timeout: 30_000 })

    // 管理员先授权自己的账号，才能同步（每用户凭据的服务用调用者自己的凭据）
    await connectService(admin.page, title, fake, adminUser)

    // 同步工具并批准全部
    await admin.page.goto('/admin/federation')
    await admin.page.getByRole('button', { name: title }).click()
    const drawer = admin.page.locator('.ant-drawer').filter({ hasText: title })
    await expect(drawer).toBeVisible({ timeout: 30_000 })
    await drawer.getByRole('button', { name: '同步' }).click()
    // 同步是高风险操作：确认对话框后才会真正访问外部服务
    await approveConfirm(admin.page)
    // 等工具行出现（pending），全选后批准
    await expect(drawer.locator('table tbody tr').filter({ hasText: 'whoami' })).toBeVisible({ timeout: 60_000 })
    await drawer.locator('table thead input[type="checkbox"]').check()
    await drawer.getByRole('button', { name: '批准所选' }).click()
    // ConfirmButton 的气泡确认
    const pop = admin.page.locator('.ant-popconfirm').filter({ hasText: '批准后外部描述' })
    await expect(pop).toBeVisible()
    await pop.getByRole('button', { name: '批准所选' }).click()
    await approveConfirm(admin.page)
    await expect(drawer.locator('table tbody tr').filter({ hasText: 'whoami' })).not.toContainText('待批准', {
      timeout: 30_000,
    })
    await admin.page.keyboard.press('Escape')

    // 两个员工分别用自己的浏览器上下文授权自己的外部账号
    const aliceCtx = await openContext(browser, baseURL)
    await login(aliceCtx.page, alice.username, alice.password, '/assistant')
    await connectService(aliceCtx.page, title, fake, alice.username)

    const bobCtx = await openContext(browser, baseURL)
    await login(bobCtx.page, bob.username, bob.password, '/assistant')
    await connectService(bobCtx.page, title, fake, bob.username)

    // 助理调用外部 MCP 工具：每个用户应看到自己的外部账号
    // 部署里可能留有以前评测登记的 MCP 服务（本地假服务已关闭）；用精确的能力 ID 指定本次服务，避免模型选到旧连接。
    const askWhoAmI = `只调用外部能力 platform.ext.${prefix}.whoami（服务 ${title}），不要调用其他外部服务；告诉我当前授权用户是谁。只回答用户名，不要提问。`
    for (const [who, username] of [
      [aliceCtx.page, alice.username],
      [bobCtx.page, bob.username],
    ] as const) {
      await newConversation(who)
      await sendMessage(who, askWhoAmI)
      const reply = await waitTask(who, `whoami ${username}`)
      expect(reply, `回复应体现授权账号 ${username}：${reply}`).toContain(username)
    }

    // 外部服务实际收到的调用也按用户隔离
    const whoamiUsers = fake.calls.filter((c) => c.name === 'whoami').map((c) => c.user)
    expect(whoamiUsers).toEqual(expect.arrayContaining([alice.username, bob.username]))

    await aliceCtx.ctx.close()
    await bobCtx.ctx.close()
    await admin.ctx.close()
  })
})
