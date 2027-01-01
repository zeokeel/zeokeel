// 真实本地账号 OAuth（授权码 + PKCE）+ 平台 MCP 端点（本地/手动）：
// 管理员在界面上从 crm 模板新建应用、在角色页把两个本地账号加入销售角色、在 OAuth 客户端页登记客户端；
// 两个员工分别在浏览器里登录并同意授权，拿到各自 token；通过 MCP 协议客户端创建/查询客户；
// 验证销售角色数据范围隔离（alice 的客户 bob 看不到）与只读 scope 的写操作被拒绝。
// 浏览器负责登录、同意授权、确认写操作；MCP 调用与 token 交换是 OAuth/MCP 协议客户端行为。
import { createHash, randomBytes } from 'node:crypto'
import type { Page } from '@playwright/test'
import { ConfirmPage, ConsentPage, LoginPage } from '../../pages/index.ts'
import { callTool, rpc, toolText, REDIRECT_URI } from '../../support/mcp-real.ts'
import { liveEnabled, liveUser } from '../../support/live.ts'
import { expect, pickOption, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

async function approveConfirm(page: Page): Promise<void> {
  const dialog = page.getByRole('dialog').filter({ hasText: '确认操作' })
  await expect(dialog).toBeVisible({ timeout: 30_000 })
  await dialog.locator('[data-action="approve"]').click()
  await expect(dialog).toBeHidden({ timeout: 30_000 })
}

async function login(page: Page, username: string, password: string, next: string): Promise<void> {
  await page.setViewportSize({ width: 1440, height: 900 })
  const l = new LoginPage(page)
  await l.goto(next)
  await l.login(username, password)
}

async function createTemplateApp(page: Page, key: string, name: string): Promise<void> {
  await page.goto('/admin/apps')
  await page.locator('[data-action="create-app"]').first().click()
  const form = page.getByRole('dialog').filter({ has: page.getByLabel('应用标识') })
  await form.getByLabel('应用标识').fill(key)
  await form.getByLabel('名称', { exact: true }).fill(name)
  await form.getByLabel('模板').fill('crm')
  await form.getByRole('button', { name: /创\s*建/ }).click()
  await expect(form).toBeHidden({ timeout: 30_000 })
}

async function bindRole(page: Page, appKey: string, displayName: string): Promise<void> {
  // 模板建库是异步的：应用就绪前角色页可能还没有 sales 角色，重试刷新直到出现
  const deadline = Date.now() + 120_000
  for (;;) {
    await page.goto(`/studio/${appKey}/roles`)
    const role = page.locator('[data-role="sales"]')
    try {
      await expect(role).toBeVisible({ timeout: 15_000 })
      break
    } catch (e) {
      if (Date.now() > deadline) throw e
    }
  }
  await page.locator('[data-zk="role-row"][data-role="sales"]').getByRole('radio').check()
  await page.locator('[data-action="role-add-member"]').click()
  const dlg = page.getByRole('dialog').filter({ hasText: '添加成员' })
  await expect(dlg).toBeVisible({ timeout: 30_000 })
  const userInput = dlg.getByLabel('员工', { exact: true })
  await userInput.click()
  await userInput.fill(displayName)
  const option = page.locator('.ant-select-dropdown:visible .ant-select-item-option').first()
  await expect(option).toBeVisible({ timeout: 30_000 })
  await option.click()
  await dlg.getByRole('button', { name: /^(保\s*存|确\s*定)$/ }).click()
  // role.bind 可能要求人工确认
  const confirm = page.getByRole('dialog').filter({ hasText: '确认操作' })
  await expect(confirm).toBeVisible({ timeout: 30_000 })
  await confirm.locator('[data-action="approve"]').click()
  await expect(confirm).toBeHidden({ timeout: 30_000 })
}

async function createOAuthClient(page: Page, name: string): Promise<string> {
  await page.goto('/admin/oauth-clients')
  await page.getByRole('button', { name: '新建客户端' }).click()
  const dlg = page.getByRole('dialog').filter({ hasText: '新建客户端' })
  await expect(dlg).toBeVisible({ timeout: 30_000 })
  await dlg.getByLabel('名称', { exact: true }).fill(name)
  await dlg.getByLabel('类型').click()
  await pickOption(page, '已登记')
  await dlg.getByLabel('回调地址（每行一个）').fill(REDIRECT_URI)
  await dlg.getByRole('button', { name: /创\s*建/ }).click()
  // 高风险操作走全局确认对话框
  const confirm = page.getByRole('dialog').filter({ hasText: '确认操作' })
  if ((await confirm.count()) > 0) await approveConfirm(page)
  const result = page.getByRole('dialog').filter({ hasText: '客户端 ID' })
  await expect(result).toBeVisible({ timeout: 30_000 })
  const clientId = (await result.locator('code').first().innerText()).trim()
  expect(clientId.length).toBeGreaterThan(3)
  await result.getByRole('button', { name: /完\s*成/ }).click()
  await expect(result).toBeHidden({ timeout: 15_000 })
  return clientId
}

/** 浏览器登录后的本地 OAuth 授权码 + PKCE：同意页由人点击“允许”，token 交换是协议客户端行为。 */
async function authorizeWithClient(
  page: Page,
  baseURL: string,
  clientId: string,
  resource: string,
  scope: string,
): Promise<string> {
  await page
    .context()
    .route(`${REDIRECT_URI}**`, (r) => r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>callback</title>ok' }))
  const verifier = randomBytes(32).toString('base64url')
  const challenge = createHash('sha256').update(verifier).digest('base64url')
  const state = randomBytes(8).toString('hex')
  const q = new URLSearchParams({
    response_type: 'code',
    client_id: clientId,
    redirect_uri: REDIRECT_URI,
    scope,
    state,
    code_challenge: challenge,
    code_challenge_method: 'S256',
    resource,
  })
  await page.goto(`/oauth/authorize?${q}`)
  if (page.url().includes('/consent/')) {
    const consent = new ConsentPage(page)
    for (const s of scope.split(' ')) await expect(consent.scope(s)).toBeVisible()
    await consent.approve()
  }
  await page.waitForURL(`${REDIRECT_URI}**`, { timeout: 30_000 })
  const cb = new URL(page.url())
  expect(cb.searchParams.get('state')).toBe(state)
  const code = cb.searchParams.get('code') ?? ''
  expect(code).not.toBe('')
  const r = await page.request.post(`${baseURL}/oauth/token`, {
    form: {
      grant_type: 'authorization_code',
      code,
      redirect_uri: REDIRECT_URI,
      client_id: clientId,
      code_verifier: verifier,
      resource,
    },
  })
  expect(r.status(), await r.text()).toBe(200)
  return String(((await r.json()) as { access_token: string }).access_token)
}

test.describe.serial('真实模型/本地账号：OAuth 客户端 + 平台 MCP 权限隔离', () => {
  test('界面建应用/绑角色/建 OAuth 客户端 → 两个员工授权 → MCP 调用与隔离 @real', async ({ browser, baseURL }) => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1')
    const alice = liveUser('alice')
    const bob = liveUser('bob')
    test.skip(!alice || !bob || !baseURL || !adminPass, '缺少测试账号或 baseURL')
    if (!alice || !bob || !baseURL) return
    test.setTimeout(600_000)

    const suffix = Date.now().toString(36).slice(-5)
    const appKey = `crm${suffix}`
    const adminCtx = await browser.newContext({ baseURL, viewport: { width: 1440, height: 900 }, locale: 'zh-CN' })
    const admin = await adminCtx.newPage()
    await login(admin, adminUser, adminPass, '/admin/apps')
    await createTemplateApp(admin, appKey, `CRM-${suffix}`)

    // 模板建库是异步的：等应用出现在列表，再在角色页把两个本地账号绑定到 sales（数据范围：本人负责）
    await admin.goto('/admin/apps')
    await expect(admin.getByRole('row').filter({ hasText: appKey })).toBeVisible({ timeout: 120_000 })
    await bindRole(admin, appKey, alice.username)
    await bindRole(admin, appKey, bob.username)

    const clientName = `Eval OAuth ${suffix}`
    const clientId = await createOAuthClient(admin, clientName)
    const resource = `${baseURL}/mcp/apps/${appKey}`
    const scopeAlice = `app:${appKey}:read app:${appKey}:write`
    const scopeBob = `app:${appKey}:read`

    // Alice：写 token + 浏览器同意 → 通过 MCP 创建客户
    const aliceCtx = await browser.newContext({ baseURL, viewport: { width: 1440, height: 900 }, locale: 'zh-CN' })
    const alicePage = await aliceCtx.newPage()
    await login(alicePage, alice.username, alice.password, '/assistant')
    const aliceToken = await authorizeWithClient(alicePage, baseURL, clientId, resource, scopeAlice)
    const tools = await rpc(alicePage.request, resource, aliceToken, 'tools/list', {})
    const names = ((tools.result?.tools ?? []) as Array<{ name: string }>).map((t) => t.name)
    expect(names).toEqual(expect.arrayContaining(['customer_query']))

    const stamp = Date.now().toString(36)
    const customerName = `MCP-隔离-${stamp}`
    const created = await callTool(alicePage, alicePage.request, resource, aliceToken, 'customer_create', { name: customerName }, { via: 'catalog', clientName })
    expect(created.confirmed).toBe(true)
    const aliceQ = await rpc(alicePage.request, resource, aliceToken, 'tools/call', {
      name: 'customer_query',
      arguments: { limit: 200 },
    })
    expect(toolText(aliceQ)).toContain(customerName)

    // Bob：只读 token → 看不到 Alice 的客户；只读 scope 写操作被拒绝
    const bobCtx = await browser.newContext({ baseURL, viewport: { width: 1440, height: 900 }, locale: 'zh-CN' })
    const bobPage = await bobCtx.newPage()
    await login(bobPage, bob.username, bob.password, '/assistant')
    const bobToken = await authorizeWithClient(bobPage, baseURL, clientId, resource, scopeBob)
    const bobQ = await rpc(bobPage.request, resource, bobToken, 'tools/call', {
      name: 'customer_query',
      arguments: { limit: 200 },
    })
    expect(toolText(bobQ)).not.toContain(customerName)

    const bobWrite = await rpc(bobPage.request, resource, bobToken, 'tools/call', {
      name: 'catalog_invoke',
      arguments: { name: 'customer_create', arguments: { name: `MCP-越权-${stamp}` } },
    })
    const denied =
      bobWrite.status === 403 ||
      bobWrite.error !== undefined ||
      bobWrite.result?.isError === true ||
      /权限|scope|禁止|未授权|forbidden|denied/i.test(JSON.stringify(bobWrite))
    expect(denied, `只读 token 的写操作应被拒绝：${JSON.stringify(bobWrite)}`).toBe(true)

    await aliceCtx.close()
    await bobCtx.close()
    await adminCtx.close()
  })
})
