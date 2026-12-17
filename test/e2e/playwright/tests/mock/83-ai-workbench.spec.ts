// AI 工作台第二版（第 21.3.3 节，ADR-220～224）：员工进来是以对话为中心的 AI 工作台——
// 没有后台式侧栏；首屏问候 + 居中输入 + 按应用生成的示例 + 待处理 + 应用卡片 + 浏览器引导；应用在左侧栏 "我的应用"、
// 首屏卡片与输入框 "应用" 中（第五轮顶栏只留通知与用户菜单，ADR-287～288）；
// 助理电脑只在相关时刻提示；1440 / 375 / 暗色；管理员访问 /assistant 也是新布局，默认首页不变。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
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

test('员工 1440：AI 首页（问候、输入框、待办条、下一步建议；无构建入口）；侧栏 "我的应用" 打开应用与原工作台 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/')
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(page.locator('[data-zk="ai-shell"]')).toBeVisible()
  // 统一外壳（ADR-424）：没有顶部 header；搜索在侧栏顶部，头像、任务、通知在侧栏底部
  await expect(page.locator('header:not(main header)')).toHaveCount(0)
  await expect(page.locator('[data-zk="app-sider"] [data-zk="sidebar-search"]')).toBeVisible()
  await expect(page.locator('[data-zk="sidebar-dock"] [data-action="user-menu"]')).toBeVisible()
  await expect(page.locator('[data-zk="ai-greeting"]')).toContainText('张销售')
  // 输入框在首屏中间（不在页面底部）
  const box = await page.locator('[data-zk="assistant-composer"]').boundingBox()
  expect(box && box.y + box.height).toBeLessThan(700)
  // AI 首页（ADR-441）：员工没有 "对话 / 构建应用" 切换；待办大数字条、下一步建议（试试助理只填入输入框、连接浏览器）
  await expect(page.locator('[data-zk="home-mode"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  const next = page.locator('[data-zk="home-next"]')
  await expect(next.locator('[data-step="browser"] a[href="/me/browser"]')).toBeVisible()
  await next.locator('[data-action="home-next-tryAssistant"]').click()
  await expect(page.locator('[data-zk="assistant-input"]')).toHaveValue(/汇总本周我的待办/)
  expect(backend.callsOf('platform.assistant.personal.chat')).toHaveLength(0)
  await expect(page.locator('body')).not.toContainText('构建应用')
  // 首屏没有右侧面板、没有常驻告警
  await expect(page.locator('[data-zk="assistant-context"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="workspace-usage"]')).toHaveCount(0)
  await page.locator('[data-zk="assistant-input"]').fill('')
  await shot(page, 'aiwork-01-home-1440')

  // 侧栏 "应用（N）" 弹层：应用直达 + 全部应用（我的应用页；工作台已取消，ADR-287、424）
  await expect(page.locator('[data-action="ai-launcher"]')).toHaveCount(0)
  await page.locator('[data-action="ai-rail-apps-open"]').click()
  const railApps = page.locator('[data-zk="ai-rail-apps-panel"]')
  await expect(railApps.locator('[data-zk="ai-rail-app"][data-app="crm"]')).toHaveAttribute('href', '/a/crm')
  await railApps.locator('[data-action="ai-launcher-classic"]').click()
  await expect(page).toHaveURL(/\/apps$/)
  // 我的应用也在同一外壳内
  await expect(page.locator('[data-zk="ai-shell"] [data-zk="app-sider"]')).toBeVisible()
})

test('员工：输入框 "应用" 与 @ 提及插入应用名；会话历史可收起 @mock', async ({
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
  const input = page.locator('[data-zk="assistant-input"]')
  // 应用按钮与 @ 都把应用加为输入框上方的标签（ADR-346，取代 ADR-222 的「应用名」文字）
  await page.locator('[data-action="assistant-apps"]').click()
  await page.locator('[data-action="assistant-app-pick"][data-app="crm"]').click()
  await expect(page.locator('[data-zk="assistant-ref-chip"][data-type="app"]')).toHaveText(/客户关系管理/)
  await expect(input).toHaveValue('')
  await page.locator('[data-action="assistant-ref-remove"]').click()
  await expect(page.locator('[data-zk="assistant-ref-chip"]')).toHaveCount(0)
  await input.pressSequentially('帮我在@')
  await expect(page.locator('[data-zk="assistant-ref-picker"]')).toBeVisible()
  await page.locator('[data-action="assistant-ref-option"][data-key="app:crm"]').click()
  await expect(input).toHaveValue('帮我在')
  await expect(page.locator('[data-zk="assistant-ref-chip"][data-type="app"]')).toHaveText(/客户关系管理/)
  // 收起会话历史，再展开
  await expect(page.locator('[data-zk="app-sider"]')).toBeVisible()
  await page.locator('[data-action^="sider-"]').click()
  await expect(page.locator('[data-zk="app-sider"]')).toHaveCount(0)
  await page.locator('[data-action^="sider-"]').click()
  await expect(page.locator('[data-zk="app-sider"]')).toBeVisible()
})

test('员工：对话中步骤折叠、右侧面板按需出现；顶栏待处理胶囊 @mock', async ({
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
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
  await page.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await expect(page.locator('[data-action="assistant-send"]')).toBeEnabled()
  await page.locator('[data-action="assistant-send"]').click()
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat).toContainText('本周新增 2 条商机')
  await expect(chat.locator('[data-zk="chat-process"]').first()).toContainText('处理过程')
  await expect(chat.locator('[data-zk="chat-tool"]')).toHaveCount(0)
  // 有产出文件 → 顶栏出现 "本对话"，抽屉里列出文件（ADR-425）
  await page.locator('[data-action="assistant-open-right"]').click()
  await expect(page.locator('[data-zk="assistant-context-files"]')).toContainText('本周商机.csv')
  await page.keyboard.press('Escape')
  await expect(page.locator('body')).not.toContainText('crm.opportunity.list')
  await shot(page, 'aiwork-03-chat-1440')
  await chat.locator('[data-action="assistant-process-toggle"]').first().click()
  await expect(chat.locator('[data-zk="chat-tool"]').first()).toBeVisible()
  await shot(page, 'aiwork-04-steps-expanded-1440')

  // 等待确认的对话：回到新对话首屏时出现待处理提示
  await page.locator('[data-action="assistant-new-conversation"]').click()
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await expect(page.locator('[data-action="assistant-send"]')).toBeEnabled()
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible()
  await expect(page.locator('[data-zk="ai-pending-pill"]')).toBeVisible()
  await page.locator('[data-action="assistant-new-conversation"]').click()
  // 待处理由首页待办条承担（ADR-441）："助理等我回复" 为 1，直达待我处理
  const waiting = page.locator('[data-zk="home-todo-tile"][data-key="assistant"]')
  await expect(waiting).toHaveAttribute('href', '/todo')
  await expect(waiting.locator('.zk-home-num')).toHaveText('1')
})

test('助理电脑未开启：不常驻告警；点上传或说到表格时才提示 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context, { runtimeOff: true, browser: 'online' })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
  await expect(page.locator('[data-zk="assistant-computer-hint"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="workspace-usage"]')).toHaveCount(0)
  // 已连接浏览器：状态在左侧栏底部，首屏不重复（ADR-287）
  await expect(page.locator('[data-zk="home-next"] [data-step="browser"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="ai-rail-browser"]')).toHaveAttribute('data-state', 'online')
  await expect(page.locator('[data-zk="ai-rail-browser"]')).toContainText('浏览器已连接')
  await page.locator('[data-zk="assistant-input"]').fill('帮我把这份表格整理一下')
  await expect(page.locator('[data-zk="assistant-computer-hint"]')).toContainText('助理电脑未开启')
  await page.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await expect(page.locator('[data-zk="assistant-computer-hint"]')).toHaveCount(0)
  await page.locator('[data-action="assistant-upload"]').click()
  await expect(page.locator('[data-zk="assistant-computer-hint"]')).toContainText('暂时不能上传文件')
  await shot(page, 'aiwork-05-computer-off-1440')
})

test('暗色 1440 与 375：首屏与对话 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await shot(page, 'aiwork-06-home-dark-1440')

  await page.setViewportSize({ width: 375, height: 812 })
  await expect(page.locator('[data-zk="app-sider"]')).toHaveCount(0)
  await noHorizontalScroll(page)
  await shot(page, 'aiwork-07-home-dark-375')
  await page.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('本周新增 2 条商机')
  await noHorizontalScroll(page)
  await shot(page, 'aiwork-08-chat-dark-375')
  await page.locator('[data-action^="sider-"]').click()
  await expect(page.locator('[data-zk="assistant-conversation-row"]')).toHaveCount(1)
  // 抽屉里同样有搜索、头像与个人菜单、任务、通知（ADR-424）
  const drawer = page.locator('.zk-shell-drawer')
  await expect(drawer.locator('[data-zk="sidebar-search"]')).toBeVisible()
  await expect(drawer.locator('[data-zk="sidebar-dock"] [data-action="user-menu"]')).toBeVisible()
  await expect(drawer.locator('[data-zk="sidebar-dock"] [data-action="task-center"]')).toBeVisible()
  await expect(drawer.locator('[data-zk="sidebar-dock"] [data-action="notification-bell"]')).toBeVisible()
  await shot(page, 'aiwork-09-history-drawer-375')
})

test('375 浅色：首屏单栏，输入与示例完整可见 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()
  await expect(page.locator('[data-action="assistant-send"]')).toBeVisible()
  await noHorizontalScroll(page)
  await shot(page, 'aiwork-10-home-375')
})

test('管理员：全站同一外壳；底部 "管理后台" 进入后侧栏换成管理分组，"返回 AI" 回到对话 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="ai-shell"]')).toBeVisible()
  await expect(page.locator('[data-zk="console-shell"]')).toHaveCount(0)
  await shot(page, 'aiwork-11-admin-assistant-1440')
  const side = page.locator('[data-zk="app-sider"]')
  await side.locator('[data-action="admin-entry"]').click()
  await expect(page).toHaveURL(/\/admin\//)
  await expect(side.locator('[data-zk="admin-nav"]')).toBeVisible()
  await expect(side.locator('[data-action="admin-entry"]')).toHaveAttribute('aria-current', 'page')
  await expect(side.locator('[data-action="assistant-new-conversation"]')).toHaveCount(0)
  await expect(page.locator('header:not(main header)')).toHaveCount(0)
  await side.locator('[data-action="back-to-ai"]').click()
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(side.locator('[data-action="assistant-new-conversation"]')).toBeVisible()
})
