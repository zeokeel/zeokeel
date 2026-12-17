// 第六轮视觉统一、任务中心与通知、前端缺陷（ADR-351～354）：
// 两套外壳同一品牌区 / 侧栏宽度 / 顶栏按钮；头像菜单精简分组与外观切换；AI 工作台侧栏导航（工作 + 个性化）与会话行 "⋯" 菜单；
// 任务中心（进行中 / 等你处理 / 最近结束，回到对话）与任务提醒（站内提示、浏览器通知开关）；
// B6 审计业务名称、B9 任务记录页筛选、B12 手机访问桌面地址进入手机版、窄屏侧栏抽屉；深色模式。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installWechat } from '../../mock/wechat.ts'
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

const widthOf = async (page: Page, sel: string) => (await page.locator(sel).first().boundingBox())?.width ?? 0

test('统一外壳（ADR-424）：我的应用与 AI 对话同一侧栏；没有顶栏，搜索在品牌下方，头像、任务、通知在底部；可收起 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')

  await page.goto('/apps')
  const side = page.locator('[data-zk="app-sider"]')
  await expect(side.locator('[data-zk="sidebar-brand"]')).toBeVisible()
  await expect.poll(async () => Math.round(await widthOf(page, '[data-zk="app-sider"]'))).toBe(260)
  await expect(page.locator('header:not(main header)')).toHaveCount(0)
  await expect(page.locator('[data-zk="console-topbar"]')).toHaveCount(0)
  // 品牌 → 搜索 → AI 侧栏（新对话、两行图标、应用、对话）→ 底部
  const y = async (sel: string) => (await side.locator(sel).first().boundingBox())?.y ?? -1
  const ys = [
    await y('[data-zk="sidebar-brand"]'),
    await y('[data-zk="sidebar-search"]'),
    await y('[data-action="assistant-new-conversation"]'),
    await y('[data-zk="sidebar-dock"]'),
  ]
  expect(ys.every((v) => v >= 0)).toBe(true)
  expect(ys).toEqual([...ys].sort((p, q) => p - q))
  const dock = side.locator('[data-zk="sidebar-dock"]')
  for (const a of ['user-menu', 'admin-entry', 'task-center', 'notification-bell'])
    await expect(dock.locator(`[data-action="${a}"]`)).toBeVisible()
  // 不再有 "工作台" 导航项
  await expect(side.getByRole('link', { name: '工作台', exact: true })).toHaveCount(0)
  await shot(page, 'r6v-01-console-1440')

  // 收起：侧栏隐藏，内容区顶部的页面工具条有 "展开侧栏"
  await side.locator('[data-zk="sidebar-brand"] [data-action="sider-toggle"]').click()
  await expect(page.locator('[data-zk="app-sider"]')).toHaveCount(0)
  await page.locator('[data-zk="shell-pagebar"] [data-action="sider-toggle"]').click()
  await expect(side).toBeVisible()

  // AI 对话：同一侧栏（同宽），页面工具条只有本对话的东西，没有任务与头像
  await page.goto('/assistant')
  await expect.poll(async () => Math.round(await widthOf(page, '[data-zk="app-sider"]'))).toBe(260)
  await expect(page.locator('[data-zk="shell-pagebar"] [data-action="task-center"]')).toHaveCount(0)
  await expect(dock.locator('[data-action="task-center"]')).toBeVisible()
  await shot(page, 'r6v-02-assistant-1440')
})

test('头像菜单：账户信息 · 设置 · 外观 · 退出；切换深色立即生效并保存 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/apps')
  await page.locator('[data-action="user-menu"]').click()
  const menu = page.locator('.ant-dropdown:visible [role="menu"]').first()
  await expect(page.locator('[data-zk="user-menu-who"]')).toBeVisible()
  // 原来平铺的十几项个人设置不再出现
  for (const name of ['安全设置', '我的授权', 'API 令牌', '全部个人设置'])
    await expect(menu.getByRole('menuitem', { name })).toHaveCount(0)
  const items = await menu.locator(':scope > li[role="menuitem"], :scope > li[role="none"] > [role="menuitem"]').count()
  expect(items).toBeLessThanOrEqual(7)
  await shot(page, 'r6v-03-user-menu')
  await menu.getByRole('menuitem', { name: /外观/ }).hover()
  await page.locator('[data-zk="user-menu-theme"][data-value="dark"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  expect(backend.callsOf('platform.ui.preferences.set').map((c) => c.args)).toContainEqual({
    key: 'theme',
    value: 'dark',
  })
  await shot(page, 'r6v-04-console-dark')
  // 设置入口进入 /me，左侧导航列出全部个人设置
  await page.locator('[data-action="user-menu"]').click()
  await page.locator('.ant-dropdown:visible').getByRole('menuitem', { name: /设置$/ }).first().click()
  await expect(page).toHaveURL(/\/me$/)
  await expect(page.locator('[data-zk="app-sider"]').getByRole('link', { name: '安全设置' })).toBeVisible()
  await expect(page.locator('[data-zk="app-sider"] [data-action="back-to-ai"]')).toBeVisible()
})

test('员工：AI 工作台侧栏导航（工作 + 个性化）、会话行 "⋯" 菜单重命名与删除、未结束任务为小圆点 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const rail = page.locator('[data-zk="app-sider"]')
  const nav = rail.locator('[data-zk="ai-rail-nav"]')
  await expect(nav.locator('[data-zk="ai-pending-pill"]')).toBeVisible()
  // 两行小图标（ADR-424）：短标签 + 完整名称作无障碍名称
  await expect(nav.locator('[data-action="assistant-view-all"]')).toHaveText('任务')
  await expect(nav.locator('[data-action="assistant-view-all"]')).toHaveAccessibleName('任务记录')
  await expect(nav.locator('[data-action="assistant-routines-link"]')).toHaveText('定时')
  await expect(nav.locator('[data-action="assistant-files-link"]')).toHaveAccessibleName('我的文件')
  const personal = rail.locator('[data-zk="ai-rail-personal"]')
  await expect(personal.locator('[data-action="ai-rail-memory"]')).toHaveText('记忆')
  await personal.locator('[data-action="ai-rail-memory"]').click()
  await expect(page).toHaveURL(/\/assistant\/memory$/)
  await expect(personal.locator('[data-action="ai-rail-memory"]')).toHaveAttribute('aria-current', 'page')

  // 发起一个需要确认的任务：侧栏行前有琥珀色小圆点，不再是文字标签
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible()
  // 发送后先导航到 /assistant/c/:id，列表刷新后新会话才成为当前行（高负载下都可能晚于确认卡）
  await expect(page).toHaveURL(/\/assistant\/c\//)
  const item = rail.locator('[data-zk="assistant-conversation-item"][data-active="true"]')
  await expect(item).toHaveCount(1)
  await expect(item.locator('.zk-ai-live')).toHaveAttribute('data-live', 'waiting')
  // B8：选中行底色覆盖整行（含 "⋯"），按钮在底色内
  const [wrap, more] = await Promise.all([
    item.boundingBox(),
    item.locator('[data-action="assistant-conversation-more"]').boundingBox(),
  ])
  expect(wrap && more && more.x + more.width <= wrap.x + wrap.width + 0.5).toBe(true)
  const bg = await item.evaluate((el) => getComputedStyle(el).backgroundColor)
  expect(bg).not.toBe('rgba(0, 0, 0, 0)')
  await shot(page, 'r6v-05-rail-active-row')

  // 重命名
  await item.locator('[data-action="assistant-conversation-more"]').click()
  await page.getByRole('menuitem', { name: /重命名/ }).click()
  await page.locator('.ant-modal input').fill('华东精密建档')
  await page.locator('.ant-modal .ant-btn-primary').click()
  expect(backend.callsOf('platform.assistant.conversation.rename').length).toBe(1)
  // 删除需要确认（有未结束任务时后端拒绝并列出去处——由已有用例覆盖），这里只验证确认框出现、可取消
  await item.locator('[data-action="assistant-conversation-more"]').click()
  await page.getByRole('menuitem', { name: /删除/ }).click()
  await expect(page.locator('.ant-modal-confirm')).toBeVisible()
  await page.locator('.ant-modal-confirm .ant-btn').first().click()
  await expect(page.locator('.ant-modal-confirm')).toHaveCount(0)
})

test('任务中心：空态 → 有等你确认的任务时带数量，点开回到对话；后台完成时站内提示与浏览器通知开关 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  // 无头浏览器没有系统通知中心：用桩模拟浏览器询问后 "允许"
  await page.addInitScript(() => {
    const FakeNotification = {
      permission: 'default',
      requestPermission: async () => {
        FakeNotification.permission = 'granted'
        return 'granted'
      },
    }
    Object.defineProperty(window, 'Notification', { value: FakeNotification, configurable: true })
  })
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const btn = page.locator('[data-zk="sidebar-dock"] [data-action="task-center"]')
  await btn.click()
  await expect(page.locator('[data-zk="task-center-empty"]')).toBeVisible()
  await shot(page, 'r6v-06-task-center-empty')
  await page.keyboard.press('Escape')

  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible()
  // 正在看这个对话：不弹 "助理在等你处理"（发送后地址才从 /assistant 变成 /assistant/c/…，不能抢在前面判断）
  await page.waitForTimeout(2500)
  await expect(page.locator('.ant-notification-notice')).toHaveCount(0)
  const conv = new URL(page.url()).pathname
  // 去别的页面：任务中心仍能看到并回到对话
  await page.goto('/assistant/files')
  await expect(btn.locator('.ant-badge-count')).toHaveText('1')
  await btn.click()
  const row = page.locator('[data-zk="task-center-row"]').first()
  await expect(row).toHaveAttribute('data-state', 'waiting_approval')
  await expect(row).toContainText('等你确认操作')
  await shot(page, 'r6v-07-task-center-waiting')
  await row.click()
  await expect(page).toHaveURL(new RegExp(`${conv}\\?task=`))

  // 浏览器通知开关：授权后开启，记在本浏览器（无头浏览器没有通知中心：用桩模拟 "允许"）
  await btn.click()
  // 等弹层放大动画结束再点：动画中小开关仍在移动，点击坐标可能落在开关外（全量并发时偶发）
  await expect(page.locator('.ant-popover:has([data-zk="task-center"])')).not.toHaveClass(/ant-zoom-big/)
  const toggle = page.locator('[data-action="desktop-notify-toggle"]')
  await toggle.click()
  await expect(page.locator('[data-zk="desktop-notify"]')).toHaveAttribute('data-mode', 'on')
  expect(await page.evaluate(() => localStorage.getItem('zeokeel.desktopNotify'))).toBe('1')
  await page.keyboard.press('Escape')
})

test('任务中心：任务在你看别的页面时完成 → 站内提示 "任务已完成"，点 "查看" 回到对话 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await page.clock.install()
  const { tasks } = await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible()
  await page.goto('/assistant/files')
  await expect(page.locator('[data-action="task-center"] .ant-badge-count')).toHaveText('1')
  // 后端把任务推进到完成（模拟员工在别处确认后助理做完）
  for (const t of tasks.values()) {
    t.state = 'done'
    t.updatedAt = new Date().toISOString()
  }
  await page.clock.runFor(11_000)
  const toast = page.locator('.ant-notification-notice').filter({ hasText: '任务已完成' })
  await expect(toast).toBeVisible()
  await shot(page, 'r6v-08-task-done-toast')
  await toast.getByRole('button', { name: '查看' }).click()
  await expect(page).toHaveURL(/\/assistant\/c\/.+\?task=/)
})

test('任务中心出错时说明原因，不影响其他按钮；没有个人助理的人看不到任务按钮 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  backend.on('platform.agent.task.list', () => {
    throw new Error('boom')
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/apps')
  const btn = page.locator('[data-action="task-center"]')
  if ((await btn.count()) > 0) {
    await btn.click()
    await expect(page.getByText('任务列表暂时打不开')).toBeVisible()
    await page.keyboard.press('Escape')
  }
  await expect(page.locator('[data-action="user-menu"]')).toBeVisible()
  // 没有个人助理能力：不显示任务中心
  backend.caps.delete('platform.assistant.personal.chat')
  await page.goto('/apps')
  await expect(page.locator('[data-zk="sidebar-dock"]')).toBeVisible()
  await expect(page.locator('[data-action="task-center"]')).toHaveCount(0)
})

test('B6 审计：能力、渠道、客户端都显示业务名称 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  backend.on('platform.audit.query', () => ({
    items: [
      {
        id: 'a1',
        at: '2026-12-16T01:00:00Z',
        userId: null,
        clientId: 'runtime',
        channel: 'runtime',
        capabilityId: 'platform.runtime.exec',
        outcome: 'ok',
        durationMs: 120,
      },
      {
        id: 'a2',
        at: '2026-12-16T01:01:00Z',
        userId: null,
        clientId: 'agent:0193a5c0-0000-7000-8000-00000000e001',
        channel: 'agent',
        capabilityId: 'platform.browser.navigate',
        outcome: 'ok',
        durationMs: 80,
      },
    ],
  }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/audit')
  const body = page.locator('.ant-table-tbody')
  await expect(body).toContainText('运行命令或脚本')
  await expect(body).toContainText('浏览器打开网页')
  await expect(body).toContainText('助理电脑')
  await expect(body).toContainText('助理任务')
  await expect(body).toContainText('个人助理')
  await expect(body).not.toContainText('platform.runtime.exec')
  await expect(body).not.toContainText(/\bruntime\b/)
  await shot(page, 'r6v-09-audit')
})

test('B9 任务记录：没有 "去助理工作台" 主按钮，按状态筛选 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/tasks')
  await expect(page.locator('[data-action="tasks-empty-go"]')).toBeVisible()
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible()
  await page.goto('/assistant/tasks')
  await expect(page.getByText('去助理工作台')).toHaveCount(0)
  await expect(page.locator('main .ant-btn-primary:visible')).toHaveCount(0)
  const filter = page.locator('[data-zk="tasks-filter"]')
  await filter.getByText('已结束').click()
  await expect(page.getByText('没有符合条件的任务')).toBeVisible()
  await filter.getByText('等你处理').click()
  await expect(page.locator('[data-action="task-open-link"]')).toHaveCount(1)
  await shot(page, 'r6v-10-tasks-filter')
})

test.describe('B12 手机访问桌面地址', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  test('触屏窄屏打开 /assistant 进入手机版；选了电脑版（desktop=1）本次会话不再跳 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/assistant')
    await expect(page).toHaveURL(/\/m\/assistant$/)
    await page.goto('/?desktop=1')
    await page.goto('/assistant/tasks')
    await expect(page).toHaveURL(/\/assistant\/tasks$/)
    await noHorizontalScroll(page)
  })
})

test('窄窗口（< 900）：侧栏改为抽屉（含搜索、头像、通知），点导航后关闭；深色模式下侧栏对比正常 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await page.setViewportSize({ width: 700, height: 900 })
  await loginAs('admin')
  await page.goto('/apps')
  await expect(page.locator('[data-zk="app-sider"]')).toHaveCount(0)
  await page.locator('[data-action="sider-drawer"]').click()
  const drawer = page.locator('.zk-shell-drawer')
  await expect(drawer.locator('[data-zk="sidebar-search"]')).toBeVisible()
  await expect(drawer.locator('[data-zk="sidebar-dock"] [data-action="user-menu"]')).toBeVisible()
  await expect(drawer.locator('[data-zk="sidebar-dock"] [data-action="notification-bell"]')).toBeVisible()
  await shot(page, 'r6v-11-narrow-drawer')
  // 没有个人助理能力的管理员：AI 位置是我的应用、待办、模板库主导航
  await drawer.getByRole('link', { name: '我的应用' }).click()
  await expect(page).toHaveURL(/\/apps$/)
  await expect(page.locator('.ant-drawer-open')).toHaveCount(0)
  await noHorizontalScroll(page)

  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/apps')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await shot(page, 'r6v-12-apps-dark')
})

test('微信在 "连接器" 页：侧栏不再单独显示（ADR-424）；未绑定 → 扫码 → 已绑定；管理员未开启时说明原因 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const wechat = installWechat(backend)
  const me = backend.users.get('sales1')?.id ?? ''
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="ai-rail-nav"]')).toBeVisible()
  await expect(page.locator('[data-zk="ai-rail-wechat"]')).toHaveCount(0)
  await page.goto('/me/connectors#wechat')
  const card = page.locator('[data-zk="connectors-wechat"]')
  await expect(card).toContainText('在微信里使用助理')
  await shot(page, 'r6v-13-rail-wechat-unbound')
  await card.locator('[data-action="assistant-wechat-bind"]').click()
  const scan = page.locator('.ant-modal').filter({ hasText: '用微信扫码绑定' })
  await expect(scan.locator('[data-zk="assistant-wechat-qr"] canvas')).toBeVisible()
  wechat.confirm(me)
  await expect(scan).toBeHidden({ timeout: 10_000 })
  await expect(card.locator('[data-zk="assistant-wechat-bound"]')).toBeVisible()
  await shot(page, 'r6v-14-rail-wechat-bound')

  // 管理员关闭：说明原因
  wechat.enabled = false
  wechat.bindings.clear()
  await page.reload()
  await expect(page.locator('[data-zk="connectors-wechat"]')).toContainText('管理员还没有开通')
})

test.describe('手机版微信状态（在 "连接器" 页）', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })
  test('未绑定提示去电脑上扫码；已绑定显示绿点 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context)
    const wechat = installWechat(backend)
    const me = backend.users.get('sales1')?.id ?? ''
    await loginAs('sales1')
    // "我的" 页不再单独显示微信（ADR-424），状态在 "连接器" 页
    await page.goto('/m/me')
    await expect(page.locator('[data-zk="me-settings"]')).toBeVisible()
    await expect(page.locator('[data-zk="m-me-wechat"]')).toHaveCount(0)
    await page.goto('/m/me/connectors')
    const entry = page.locator('[data-zk="m-connectors-wechat"]')
    await expect(entry).toHaveAttribute('data-status', 'unbound')
    await expect(entry).toContainText('请在电脑上打开「连接器」扫码绑定')
    await shot(page, 'r6v-15-m-me-wechat-unbound')
    wechat.bindings.set(me, { status: 'active', notify: true, boundAt: new Date().toISOString() })
    await page.reload()
    await expect(entry).toHaveAttribute('data-status', 'bound')
    await expect(entry).toContainText('已绑定')
    await noHorizontalScroll(page)
  })
})

test('任务中心：等你允许命令的任务标成 "等你允许命令"，不是 "等你回答"（U12） @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我看一下这个网页的标题')
  await page.locator('[data-action="assistant-send"]').click()
  await page.goto('/assistant/files')
  const btn = page.locator('[data-zk="sidebar-dock"] [data-action="task-center"]')
  await expect(btn.locator('.ant-badge-count')).toHaveText('1', { timeout: 15_000 })
  await btn.click()
  const row = page.locator('[data-zk="task-center-row"]').first()
  await expect(row).toHaveAttribute('data-state', 'waiting_user')
  await expect(row).toContainText('等你允许命令')
  await expect(row).not.toContainText('等你回答')
  await shot(page, 'r6fix2-task-center-command')
})
