// AI 工作台布局（第 21.3.3 节，ADR-287～290；第八轮侧栏重排 ADR-424）：顶栏右侧为任务、通知与用户菜单；左侧栏
// 新对话 + 搜索 → 两行小图标（待办 / 任务 / 定时 / 文件；技能 / 连接器 / 知识库 / 记忆）→ "应用（N）"（九宫格弹层，可固定）
// → 对话 → 浏览器 / 助理设置；首屏应用卡片与 "让助理帮我…" 只填入不发送；窄屏抽屉内容相同。移动端：通知直达任务卡片（?task=）、会话级命令许可可撤销、站内链接 href 带 /m。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installAutoRule } from '../../mock/autoRule.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (!SHOTS) return
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

/** 员工多几个可用应用（没有设置主色：图标按名称配色，ADR-289）。 */
function moreApps(crm: CrmScenario) {
  const extra = [
    { key: 'contract', name: '合同管理', description: '合同起草、审批与到期提醒' },
    { key: 'expense', name: '费用报销', description: '差旅与日常费用在线报销' },
    { key: 'hr', name: '人事管理', description: '入职、请假与考勤' },
    { key: 'asset', name: '固定资产', description: '资产领用、调拨与盘点' },
    { key: 'purchase', name: '采购管理', description: '请购、比价与到货验收' },
  ]
  for (const a of extra) crm.apps.push({ ...a, status: 'active' } as (typeof crm.apps)[number])
}

test('员工 1440：顶栏只有任务、通知与用户菜单；侧栏两行小图标与 "应用（N）" 弹层（固定）；首屏应用卡片 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  moreApps(crm)
  await installAssistant(backend, context, { browser: 'online' })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()

  // 没有顶栏（ADR-424）：页面工具条只放本对话的东西；任务、通知、用户菜单在侧栏底部
  await expect(page.locator('header:not(main header)')).toHaveCount(0)
  const top = page.locator('[data-zk="shell-pagebar"]')
  for (const sel of [
    '[data-action="ai-launcher"]',
    '[data-action="assistant-settings-open"]',
    '[data-zk="ai-pending-pill"]',
    '[data-action="task-center"]',
    '[data-action="user-menu"]',
  ])
    await expect(top.locator(sel)).toHaveCount(0)
  const dock = page.locator('[data-zk="app-sider"] [data-zk="sidebar-dock"]')
  for (const a of ['user-menu', 'task-center', 'notification-bell'])
    await expect(dock.locator(`[data-action="${a}"]`)).toBeVisible()

  // 侧栏（ADR-424）：新对话 + 搜索 → 两行小图标 → "应用（N）" 一行 → 对话 → 底部工具
  const rail = page.locator('[data-zk="app-sider"]')
  const apps = rail.locator('[data-action="ai-rail-apps-open"]')
  await expect(apps).toHaveText('应用（6）')
  await expect(rail.locator('[data-zk="ai-rail-app"]')).toHaveCount(0)
  // 常用应用直接列在 "应用（N）" 下（最多 3 个，ADR-488）
  await expect(rail.locator('[data-zk="ai-rail-quick-app"]')).toHaveCount(3)
  await page.screenshot({ path: test.info().outputPath('rail-quick.png') })
  const tools = rail.locator('[data-zk="ai-rail-tools"]')
  await expect(tools.locator('[data-zk="ai-pending-pill"]')).toContainText('待办')
  await expect(tools.locator('[data-zk="ai-pending-pill"]')).toHaveAttribute('aria-label', /待我处理/)
  await expect(tools.locator('[data-action="assistant-routines-link"]')).toHaveText('定时')
  await expect(tools.locator('[data-action="assistant-routines-link"]')).toHaveAccessibleName('定时任务')
  await expect(tools.locator('[data-action="assistant-files-link"]')).toBeVisible()
  await expect(tools.locator('[data-action="assistant-view-all"]')).toHaveText('任务')
  await expect(tools.locator('[data-action="assistant-view-all"]')).toHaveAccessibleName('任务记录')
  // 两行图标总高约 100px
  const navBox = await rail.locator('[data-zk="ai-rail-nav"]').boundingBox()
  expect(navBox?.height ?? 0).toBeLessThanOrEqual(110)
  // 底部：浏览器状态与助理设置（ADR-351）
  const foot = rail.locator('[data-zk="ai-rail-status"]')
  await expect(foot.locator('[data-zk="ai-rail-browser"]')).toHaveAttribute('data-state', 'online')
  await expect(foot.locator('[data-action="assistant-settings-open"]')).toBeVisible()

  // 首页不再有 "我的应用" 卡片墙（ADR-441）：应用在侧栏 "应用（N）" 九宫格
  await expect(page.locator('[data-zk="ai-app-card"]')).toHaveCount(0)
  await shot(page, 'r5shell-01-home-1440-light')

  // 应用弹层（九宫格）：全部列出；固定 "采购管理" 后排在第一个，写入个人偏好
  await apps.click()
  const panel = page.locator('[data-zk="ai-rail-apps-panel"]')
  await expect(panel.locator('[data-zk="ai-rail-app"]')).toHaveCount(6)
  const tile = panel.locator('.zk-ai-app-tile', { has: page.locator('[data-app="purchase"]') })
  await tile.hover()
  await tile.locator('[data-action="ai-rail-app-pin"]').click()
  await expect(panel.locator('[data-zk="ai-rail-app"]').first()).toHaveAttribute('data-app', 'purchase')
  const set = backend.callsOf('platform.ui.preferences.set').map((c) => c.args)
  expect(set).toContainEqual({ key: 'assistant.pinnedApps', value: ['purchase'] })
  await expect(panel.locator('[data-action="ai-launcher-classic"]')).toHaveAttribute('href', '/apps')
  await page.keyboard.press('Escape')
  await expect(panel).toBeHidden()

  // 键盘可达：从 "新对话" 起 Tab 依次经过搜索、图标、应用、对话区与底部工具
  await page.locator('[data-action="assistant-new-conversation"]').focus()
  const seen = new Set<string>()
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press('Tab')
    const key = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null
      return el?.dataset.zk ?? el?.dataset.action ?? ''
    })
    seen.add(key)
  }
  for (const k of [
    'ai-pending-pill',
    'assistant-routines-link',
    'ai-rail-apps-open',
    'assistant-settings-open',
    'user-menu',
  ])
    expect(seen).toContain(k)

  // 待我处理 → 抽屉
  await page.locator('[data-zk="ai-pending-pill"]').click()
  await expect(page.getByRole('dialog', { name: '待我处理' })).toBeVisible()
})

test('对话页 1440 浅色 / 暗色：顶栏干净，侧栏常驻 @mock', async ({ page, context, backend, crm, loginAs }) => {
  moreApps(crm)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('本周新增 2 条商机')
  await shot(page, 'r5shell-02-chat-1440-light')
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark', 'assistant.onboarding': 'done' } }))
  await page.reload()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('本周新增 2 条商机')
  await shot(page, 'r5shell-03-chat-1440-dark')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await shot(page, 'r5shell-04-home-1440-dark')
})

test('375 浅色 / 暗色：侧栏为抽屉（应用、对话、工具齐全），展开按钮带待处理数；首页待办条 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  moreApps(crm)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  // 先有一个等你确认的对话
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible()
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="app-sider"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="shell-pagebar"] .ant-badge-count[title*="待我处理"]')).toBeVisible()
  // 首页待办条：助理等我回复 1（ADR-441）
  await expect(page.locator('[data-zk="home-todo-tile"][data-key="assistant"] .zk-home-num')).toHaveText('1')
  await noHorizontalScroll(page)
  await shot(page, 'r5shell-05-home-375-light')
  await page.locator('[data-action^="sider-"]').click()
  const drawer = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="ai-rail-apps"]') })
  await expect(drawer.locator('[data-action="ai-rail-apps-open"]')).toHaveText('应用（6）')
  await expect(drawer.locator('[data-zk="assistant-conversation-row"]')).toHaveCount(1)
  await expect(drawer.locator('[data-zk="ai-pending-pill"] [data-zk="ai-pending-count"]')).toHaveText('1')
  await expect(drawer.locator('[data-action="assistant-settings-open"]')).toBeVisible()
  await shot(page, 'r5shell-07-drawer-375-light')
  // 抽屉里点 "应用（6）" → 弹层在下方（不溢出屏幕）；点应用：关闭弹层与抽屉并打开应用
  await drawer.locator('[data-action="ai-rail-apps-open"]').click()
  const panel = page.locator('[data-zk="ai-rail-apps-panel"]')
  await expect(panel.locator('[data-zk="ai-rail-app"]')).toHaveCount(6)
  const box = await panel.boundingBox()
  expect((box?.x ?? -1) >= 0 && (box?.x ?? 0) + (box?.width ?? 0) <= 375).toBe(true)
  await panel.locator('[data-zk="ai-rail-app"][data-app="crm"]').click()
  await expect(page).toHaveURL(/\/a\/crm/)

  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark', 'assistant.onboarding': 'done' } }))
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()
  await noHorizontalScroll(page)
  await shot(page, 'r5shell-08-home-375-dark')
  await page.locator('[data-action^="sider-"]').click()
  await expect(page.locator('.ant-drawer [data-zk="ai-rail-apps"]')).toBeVisible()
  await shot(page, 'r5shell-09-drawer-375-dark')
})

test('移动端：站内链接 href 带 /m；会话级命令许可可撤销；通知直达任务卡片（?task=） @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  const input = page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])')
  const send = async (text: string) => {
    await input.fill(text)
    await page.locator('[data-action="m-assistant-send"]').click()
  }
  // 站内链接：href 带 /m 前缀（新标签页打开也留在移动端），单击在移动端内跳转
  await send('帮我格式化周报')
  const link = page.locator('.m-bubble a', { hasText: '商机列表' })
  await expect(link).toHaveAttribute('href', '/m/a/crm/objects/opportunity')
  await expect(page).toHaveURL(/\/m\/assistant\/c\//)
  const conversationUrl = new URL(page.url())
  const firstTask = await page.locator('[data-zk="m-chat-entry"]').first().getAttribute('data-task')
  expect(firstTask).toBeTruthy()

  // 命令审批选 "本次对话内都允许" → 顶部出现许可，可撤销
  await send('用 curl 打开 example.com 网页，告诉我标题')
  await page.locator('[data-action="m-command-allow-session"]').click()
  const rule = page.locator('[data-zk="m-command-rule"]')
  await expect(rule).toContainText('本对话已允许助理直接执行命令')
  await shot(page, 'r5shell-10-m-command-rule-375')
  await rule.locator('[data-action="m-command-rule-revoke"]').click()
  await expect(rule).toHaveCount(0)
  expect(backend.callsOf('platform.assistant.command_rule.revoke')).toHaveLength(1)

  // 通知深链 ?task=：定位并高亮该任务的卡片
  await page.goto(`${conversationUrl.pathname}?task=${firstTask}`)
  const target = page.locator(`[data-zk="m-chat-entry"][data-task="${firstTask}"]`).last()
  await expect(target).toHaveClass(/m-focus-flash/)
  await expect(target).toBeInViewport()
  await shot(page, 'r5shell-11-m-focus-task-375')
  await link.first().click()
  await expect(page).toHaveURL(/\/m\/a\/crm\/objects\/opportunity/)
})

test('移动端 "我的"：助理自动执行规则可查看，撤销需二次确认 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  const autoRule = installAutoRule(backend)
  await installAssistant(backend, context, { autoRule })
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  autoRule.rules.push({
    id: 'rule-1',
    userId: backend.users.get('sales1')?.id ?? '',
    scope: 'object',
    app: 'crm',
    object: 'customer',
    label: '客户关系管理 · 客户',
    covers: ['新建客户', '修改客户'],
    createdAt: new Date().toISOString(),
    expiresAt: new Date(Date.now() + 90 * 86_400_000).toISOString(),
    revoked: false,
    useCount: 2,
  })
  await page.goto('/m/me')
  await page.locator('[data-zk="me-settings"]').getByText('助理自动执行规则').click()
  await expect(page).toHaveURL(/\/m\/me\/assistant-rules$/)
  const rule = page.locator('[data-zk="m-auto-rule"]')
  await expect(rule).toContainText('客户关系管理 · 客户')
  await expect(rule).toContainText('包括：新建客户、修改客户')
  await expect(rule).toContainText('已自动执行 2 次')
  await shot(page, 'r5shell-12-m-auto-rules-375')
  // 二次确认：取消不撤销
  await rule.locator('[data-action="m-auto-rule-revoke"]').click()
  await page.getByRole('button', { name: '取消' }).click()
  expect(backend.callsOf('platform.assistant.auto_rule.revoke')).toHaveLength(0)
  await rule.locator('[data-action="m-auto-rule-revoke"]').click()
  await page.getByRole('button', { name: '确定' }).click()
  await expect(page.locator('[data-zk="m-auto-rules"]')).toContainText('还没有自动执行规则')
  expect(backend.callsOf('platform.assistant.auto_rule.revoke')).toHaveLength(1)
})
