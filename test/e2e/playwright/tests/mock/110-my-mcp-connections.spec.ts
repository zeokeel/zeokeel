// 我的 MCP 连接（第 10.14.10 节，ADR-339～342）：
// 员工：空态 → 添加向导（需要令牌 → 令牌不对有原因 → 令牌正确看到工具 → 完成）→ 查看工具、停用、修改令牌、删除；别人的连接看不到；
// 管理员关闭后员工看到提示且不能添加；管理员在外部服务页开关并看到数量；
// 对话：调用个人连接的步骤显示 "工单系统 · 查看工单" 与插头图标，失败可展开看原因；按会话关闭连接；
// 移动端与深色模式可用；/me/mcp 改名 "在其他 AI 工具中使用" 并互相链接。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installPersonalMcp, seedPersonalMcp } from '../../mock/personalMcp.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('员工添加 MCP 连接：空态 → 向导探测需要令牌 → 令牌不对有原因 → 看到工具 → 完成 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const m = installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/mcp-connections')
  const root = page.locator('[data-zk="my-mcp"]')
  // 旧地址并入 "连接器" 页的自定义连接组（ADR-386）
  await expect(page).toHaveURL(/\/me\/connectors#custom$/)
  await expect(page.getByRole('heading', { name: '连接器', exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="connectors-group-custom"]')).toContainText('自定义连接')
  await expect(root).toContainText('还没有自定义连接')
  await expect(page.locator('[data-zk="connectors-group-custom"]')).toContainText('只有你能看到和使用')
  await expect(root.getByRole('link', { name: '在其他 AI 工具中使用' })).toHaveAttribute('href', '/me/mcp')
  await shot(page, '01-empty')

  await root.locator('[data-action="my-mcp-add"]').first().click()
  // 添加向导（第 23.5.7.3 节 D，ADR-379）：只填名称和地址 → 连接 → 平台探测
  const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
  await expect(drawer).toContainText('填上名称和地址，平台会自动判断怎么连接')
  // 不填就连接：就地提示
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  await expect(drawer).toContainText('请填写名称')
  await expect(drawer).toContainText('请填写服务地址')
  await drawer.locator('[data-field="title"]').fill('工单系统')
  await drawer.locator('[data-field="url"]').fill('ftp://x')
  await expect(drawer).toContainText('地址要以 http:// 或 https:// 开头')
  await drawer.locator('[data-field="url"]').fill('http://10.0.0.8:8080/secure/mcp')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  // 需要令牌（方式 E）：出现令牌输入框
  await expect(drawer.locator('[data-zk="my-mcp-need-token"]')).toContainText('这个服务需要访问令牌')
  await drawer.locator('[data-field="token"]').fill('wrong')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-need-token"]')).toContainText('访问令牌不对或已失效')
  await drawer.locator('[data-field="token"]').fill('tok-ok')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  const result = drawer.locator('[data-zk="my-mcp-ready"]')
  await expect(result).toContainText('连接成功，共 2 个工具')
  await expect(result).toContainText('查看工单')
  await expect(result).toContainText('只读')
  await shot(page, '02-add-test-ok')
  await drawer.locator('[data-action="my-mcp-finish"]').click()
  await expect(page.locator('.ant-message')).toContainText('已添加，读取到 2 个工具')
  const card = root.locator('[data-zk="my-mcp-server"]')
  await expect(card).toHaveCount(1)
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用 · 2 个工具')
  await expect(card).toContainText('已设置访问令牌')
  await expect(card).not.toContainText('tok-ok')
  expect(m.servers[0]).toMatchObject({ title: '工单系统', token: 'tok-ok' })
  expect(backend.callsOf('platform.federation.mine.add').at(-1)?.args).toMatchObject({ token: 'tok-ok' })
  await card.locator('[data-action="my-mcp-tools"]').click()
  await expect(card.locator('[data-zk="my-mcp-tools"]')).toContainText('关闭一个工单并写备注')
  await shot(page, '03-list')
})

test('员工管理连接：停用、修改（令牌留空不改、清除令牌后报错可修复）、删除；看不到别人的连接 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installPersonalMcp(backend)
  seedPersonalMcp(m, crm.users.sales1.id, { url: 'http://10.0.0.8:8080/secure/mcp' })
  seedPersonalMcp(m, crm.users.sales2.id, { title: '别人的知识库' })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/mcp-connections')
  const card = page.locator('[data-zk="my-mcp-server"]')
  await expect(card).toHaveCount(1)
  await expect(page.locator('[data-zk="my-mcp"]')).not.toContainText('别人的知识库')

  await card.locator('[data-action="my-mcp-toggle"]').click()
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('已停用')
  expect(m.servers[0]?.enabled).toBe(false)
  await card.locator('[data-action="my-mcp-toggle"]').click()
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用')

  // 修改名称：令牌留空不修改
  await card.locator('[data-action="my-mcp-edit"]').click()
  const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
  await expect(drawer).toContainText('已设置；留空表示不修改')
  await drawer.locator('[data-field="title"]').fill('工单')
  await drawer.locator('[data-action="my-mcp-save"]').click()
  await expect(card).toContainText('工单')
  // 只提交改动的名称：令牌、地址、请求头都不提交
  const { idempotency_key: _k, ...sent } = backend.callsOf('platform.federation.mine.update').at(-1)?.args ?? {}
  expect(sent).toEqual({ id: m.servers[0]?.id, title: '工单' })
  expect(m.servers[0]?.token).toBe('tok-ok')

  // 清除令牌 → 连接失败，卡片显示原因与 "去修改"
  await card.locator('[data-action="my-mcp-edit"]').click()
  await drawer.locator('[data-action="my-mcp-clear-token"]').click()
  await expect(drawer).toContainText('保存后将清除已设置的访问令牌')
  await drawer.locator('[data-action="my-mcp-save"]').click()
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('连接失败')
  await expect(card.locator('[data-zk="my-mcp-error"]')).toContainText('身份验证失败')
  await shot(page, '04-error')
  await card.locator('[data-zk="my-mcp-error"]').getByRole('button', { name: '去修改' }).click()
  await drawer.locator('[data-field="token"]').fill('tok-ok')
  await drawer.locator('[data-action="my-mcp-save"]').click()
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用 · 2 个工具')

  // 删除（确认）
  await card.locator('[data-action="row-more"]').click()
  await page.locator('[data-action="my-mcp-delete"]').click()
  await page
    .locator('.ant-modal-confirm')
    .getByRole('button', { name: /确\s*定|删\s*除|OK/ })
    .click()
  await expect(page.locator('[data-zk="my-mcp"]')).toContainText('还没有自定义连接')
  expect(m.servers.filter((s) => s.ownerId === crm.users.sales1.id)).toHaveLength(0)
})

test('管理员关闭个人 MCP：外部服务页开关与数量；员工看到提示且不能添加 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installPersonalMcp(backend)
  seedPersonalMcp(m, crm.users.sales1.id)
  seedPersonalMcp(m, crm.users.sales2.id, { enabled: false })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/federation')
  const adminCard = page.locator('[data-zk="personal-mcp-admin"]')
  await expect(adminCard).toContainText('允许员工添加个人 MCP 连接', { timeout: 15_000 })
  await expect(adminCard.locator('[data-zk="personal-mcp-stats"]')).toContainText(
    '2 个连接 · 2 位员工在用 · 1 个启用中',
  )
  await adminCard.locator('[data-action="personal-mcp-allow"]').click()
  await expect(adminCard).toContainText('已关闭：员工不能新增连接')
  expect(m.allowed).toBe(false)
  await shot(page, '05-admin-off')

  await loginAs('sales1')
  await page.goto('/me/mcp-connections')
  await expect(page.locator('[data-zk="my-mcp-admin-off"]')).toContainText('管理员已关闭个人 MCP 连接')
  await expect(page.locator('[data-action="my-mcp-add"]')).toBeDisabled()
  await expect(page.locator('[data-zk="my-mcp-status"]')).toContainText('管理员已关闭')
  await shot(page, '06-employee-admin-off')
  // 员工调用管理员能力：无权
  await page.goto('/admin/federation')
  await expect(page.locator('[data-zk="personal-mcp-admin"]')).toHaveCount(0)
})

test('对话：个人连接的步骤显示连接名与工具，失败可展开看原因；输入框工具行按会话关闭连接 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const m = installPersonalMcp(backend)
  seedPersonalMcp(m, crm.users.sales1.id)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  // 连接器入口在输入框下侧工具行、附件按钮旁边（ADR-444，WorkBuddy 方式）：新对话还没有会话，点开只看不改
  await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="shell-pagebar"] [data-action="mcp-session-open"]')).toHaveCount(0)
  await page.locator('[data-zk="assistant-composer"] [data-action="mcp-session-open"]').click()
  await expect(page.locator('[data-zk="mcp-session-menu"]')).toContainText('开始对话后')
  await expect(page.locator('[data-zk="mcp-session-menu"] .ant-switch-disabled').first()).toBeVisible()
  await page.keyboard.press('Escape')
  await page.locator('[data-zk="assistant-input"]').fill('查一下工单 A-1')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-assistant"]').last()).toContainText('处理中', { timeout: 15_000 })
  const toggles = page.locator('[data-action="assistant-process-toggle"]')
  for (let i = 0; i < (await toggles.count()); i++) await toggles.nth(i).click()
  const body = page.locator('[data-zk="chat-entries"]')
  await expect(body).toContainText('工单系统 · 查看工单')
  await expect(body).not.toContainText('mcp__')
  await expect(body.locator('[data-zk="step-mcp-icon"]').first()).toBeVisible()
  await shot(page, '07-chat-step')

  // 失败的步骤
  await page.locator('[data-zk="assistant-input"]').fill('再查工单 B-2')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-assistant"]').last()).toContainText('暂时连不上', { timeout: 15_000 })
  for (let i = 0; i < (await toggles.count()); i++) {
    if ((await toggles.nth(i).getAttribute('aria-expanded')) !== 'true') await toggles.nth(i).click()
  }
  const failed = body.locator('[data-step-state="error"]').last()
  await expect(failed).toContainText('工单系统 · 查看工单')
  await failed.locator('[data-action="step-toggle"]').click()
  await expect(failed.locator('[data-zk="step-mcp-error"]')).toContainText('连接超时（60 秒内没有响应）')
  await expect(failed.getByRole('link', { name: '去检查这个连接' })).toHaveAttribute('href', '/me/mcp-connections')
  await shot(page, '08-chat-step-error')

  // 本次对话关闭连接（输入框下侧工具行的连接器菜单，ADR-444；失败步骤卡的 "去检查这个连接" 已在上方验证）
  await expect(page.locator('[data-zk="shell-pagebar"] [data-action="mcp-session-open"]')).toHaveCount(0)
  await page.locator('[data-zk="assistant-composer"] [data-action="mcp-session-open"]').click()
  const menu = page.locator('[data-zk="mcp-session-menu"]')
  await expect(menu).toContainText('工单系统')
  await menu.locator('[data-action="mcp-session-toggle"]').click()
  await expect(page.locator('.ant-message')).toContainText('已在本次对话中关闭')
  const conv = page.url().split('/c/')[1]?.split(/[?#]/)[0]
  expect(m.servers[0]?.off.has(conv ?? '')).toBe(true)
  await page.keyboard.press('Escape')
  await shot(page, '09-composer-connector-menu')
})

test('移动端与深色模式：我的 MCP 连接可添加与查看 @mock', async ({ page, backend, crm, loginAs }) => {
  const m = installPersonalMcp(backend)
  seedPersonalMcp(m, crm.users.sales1.id, {
    url: 'http://down.intra/mcp',
    lastError: '地址无法访问：服务没有在运行或端口不对，请检查地址',
    tools: [],
  })
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 390, height: 844 })
  await loginAs('sales1')
  await page.goto('/me/mcp-connections')
  const card = page.locator('[data-zk="my-mcp-server"]')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('连接失败', { timeout: 15_000 })
  await shot(page, '10-mobile-dark-list', true)
  await page.locator('[data-action="my-mcp-add"]').click()
  const drawer = page.getByRole('dialog').filter({ has: page.locator('[data-field="title"]') })
  await expect(drawer).toBeVisible()
  const box = await drawer.boundingBox()
  expect(box?.width ?? 0).toBeGreaterThan(380)
  await drawer.locator('[data-field="title"]').fill('知识库')
  await drawer.locator('[data-field="url"]').fill('http://wiki.intra/mcp')
  await drawer.locator('[data-action="my-mcp-connect"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-ready"]')).toContainText('连接成功，共 2 个工具')
  await shot(page, '11-mobile-dark-add')
  await drawer.locator('[data-action="my-mcp-finish"]').click()
  await expect(card).toHaveCount(2)
})

test('/me/mcp 改名 "在其他 AI 工具中使用"，并链接到我的 MCP 连接 @mock', async ({ page, backend, loginAs }) => {
  installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/mcp')
  await expect(page.getByRole('heading', { name: '在其他 AI 工具中使用' })).toBeVisible({ timeout: 15_000 })
  await page.locator('[data-zk="my-mcp-link"]').getByRole('link', { name: '我的 MCP 连接' }).click()
  await expect(page).toHaveURL(/\/me\/connectors#custom$/)
})
