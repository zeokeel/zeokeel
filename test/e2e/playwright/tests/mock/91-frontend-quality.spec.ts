// 第四轮 D（ADR-260～263）：错误边界不白屏、员工首次使用引导、确认卡通用参数业务化、移动端上传与站点 "问助理"。
// ZEOKEEL_E2E_SHOTS_DIR 设置时保存截图（走查用）。
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { PermScenario } from '../../mock/perm.ts'
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)
async function shot(page: Page, name: string) {
  if (!SHOTS) return
  mkdirSync(SHOTS, { recursive: true })
  await animationsSettled(page)
  await page.screenshot({ path: join(SHOTS, `${name}.png`) })
}

/** 页面里不得出现 React Router 默认的英文错误页。 */
async function noDefaultErrorPage(page: Page) {
  await expect(page.getByText('Unexpected Application Error')).toHaveCount(0)
  await expect(page.getByText('Hey developer')).toHaveCount(0)
}

test('页面渲染异常：业务化错误页（诊断编号、复制、返回），外壳保留；数据恢复后重试即可 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  // 后端返回了前端预料之外的形状（文件名是对象）：文件页渲染抛异常
  let broken = true
  backend.on('platform.assistant.file.list', () => ({
    workspace: { available: true },
    items: broken
      ? [
          {
            path: 'uploads/a.txt',
            name: { bad: true },
            bytes: 3,
            mime: 'text/plain',
            modifiedAt: '2026-12-15T02:00:00Z',
          },
        ]
      : [],
    truncated: false,
  }))
  const errors: string[] = []
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/files')
  const crash = page.locator('[data-zk="crash"]')
  await expect(crash).toBeVisible()
  await expect(crash).toContainText('页面出了点问题')
  await expect(crash.locator('[data-zk="crash-ref"]')).toContainText(/诊断编号 ZK-[0-9A-Z]+-[0-9A-Z]{4}/)
  await noDefaultErrorPage(page)
  // 外壳（侧栏、底部头像与通知）仍可用
  await expect(page.locator('[data-zk="sidebar-dock"]')).toBeVisible()
  await expect(page.locator('[data-zk="app-sider"]')).toBeVisible()
  // 诊断编号写入控制台，便于 IT 检索
  const id = (await crash.locator('[data-zk="crash-ref"]').innerText()).replace(/^.*(ZK-\S+).*$/, '$1')
  expect(errors.some((e) => e.includes(id))).toBe(true)
  await shot(page, 'r4d-crash-page-1440')
  // 复制诊断信息
  await crash.locator('[data-action="crash-copy"]').click()
  await expect(crash.locator('[data-zk="crash-copied"]')).toContainText('已复制')
  const copied = await page.evaluate(() => navigator.clipboard.readText())
  expect(copied).toContain(`诊断编号：${id}`)
  expect(copied).toContain('/assistant/files')
  // 数据恢复后重试：页面正常显示
  broken = false
  await crash.locator('[data-action="crash-retry"]').click()
  await expect(page.locator('[data-zk="crash"]')).toHaveCount(0)
  await expect(page).toHaveURL(/\/assistant\/files$/)
})

test('前端模块下载失败（新版本发布后）：提示 "页面已更新" 并可刷新 @mock', async ({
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
  await expect(page.locator('[data-zk="ai-shell"]')).toBeVisible()
  await page.route(/\/assets\/PersonalAssistantTasksPage-[^/]+\.js$/, (r) => r.abort())
  await page
    .locator('[data-zk="app-sider"]')
    .getByRole('link', { name: /任务记录/ })
    .click()
  const crash = page.locator('[data-zk="crash"]')
  await expect(crash).toContainText('页面已更新')
  await expect(crash.locator('[data-action="crash-reload"]')).toBeVisible()
  await noDefaultErrorPage(page)
  await page.unroute(/\/assets\/PersonalAssistantTasksPage-[^/]+\.js$/)
  await crash.locator('[data-action="crash-reload"]').click()
  await expect(page).toHaveURL(/\/assistant\/tasks$/)
  await expect(page.locator('[data-zk="crash"]')).toHaveCount(0)
})

test('移动端页面渲染异常：同一业务化错误页，不出现英文默认错误页 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  backend.on('platform.assistant.conversation.list', () => ({
    items: [{ id: 'c-bad', title: { bad: true }, updatedAt: '2026-12-15T02:00:00Z' }],
  }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant')
  const crash = page.locator('[data-zk="crash"]')
  await expect(crash).toContainText('页面出了点问题')
  await expect(crash.locator('[data-action="crash-copy"]')).toBeVisible()
  await noDefaultErrorPage(page)
  await shot(page, 'r4d-crash-mobile-375')
})

test('AI 首页下一步建议：员工 "试试助理" 只填入输入框，有对话后不再出现；管理员有 "对话 / 构建应用" 切换 @mock', async ({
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
  const next = page.locator('[data-zk="home-next"]')
  await expect(next.locator('[data-step="tryAssistant"]')).toBeVisible()
  // 员工没有构建建议（ADR-441）
  await expect(next.locator('[data-step="firstApp"]')).toHaveCount(0)
  await shot(page, 'r8home-next-1440')
  await next.locator('[data-action="home-next-tryAssistant"]').click()
  await expect(page.locator('[data-zk="assistant-input"]')).toHaveValue(/待办/)
  expect(backend.callsOf('platform.assistant.personal.chat')).toHaveLength(0)
  await page.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('本周新增 2 条商机')
  // 已完成的建议不再显示
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await expect(page.locator('[data-zk="home-next"] [data-step="tryAssistant"]')).toHaveCount(0)

  // 管理员：输入框上方 "对话 / 构建应用"；切到构建应用为大输入框，开始构建进入新建向导
  await loginAs('admin')
  await page.goto('/')
  await expect(page).toHaveURL(/\/assistant$/)
  const mode = page.locator('[data-zk="home-mode"]')
  await expect(mode).toBeVisible()
  await mode.getByText('构建应用').click()
  const build = page.getByRole('textbox', { name: '描述你需要的业务系统' })
  await expect(build).toBeFocused()
  await build.fill('员工请假审批')
  await page.getByRole('button', { name: /开始构建/ }).click()
  await expect(page).toHaveURL(/\/new\?description=/)
})

test('顶栏搜索直接问助理：下拉末尾 "问助理：<输入>"，打开 AI 工作台并预填（不直接发送）@mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/')
  const box = page.getByRole('searchbox')
  await box.fill('上周新增的客户')
  const ask = page.locator('[data-zk="search-ask"]')
  await expect(ask).toContainText('问助理：上周新增的客户')
  await ask.click()
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(page.locator('[data-zk="assistant-input"]')).toHaveValue('上周新增的客户')
  expect(backend.callsOf('platform.assistant.personal.chat')).toHaveLength(0)
})

test('确认卡参数：接管应用显示应用名、人员姓名与原因，而不是原始键名与 ID @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const perm = new PermScenario(backend, crm)
  perm.removeOwners()
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/apps')
  const row = page.getByRole('row').filter({ hasText: 'crm' })
  await (await rowMenuItem(page, row, '接管应用')).click()
  const dlg = page.getByRole('dialog', { name: /接管应用「/ })
  await dlg.getByLabel('原因').fill('原负责人已离职')
  await dlg.locator('[data-action="takeover-ok"]').click()
  const params = page.locator('[data-section="params"]')
  await expect(params).toBeVisible()
  await expect(params).toContainText('应用')
  await expect(params).toContainText('客户关系管理')
  await expect(params).toContainText('人员')
  await expect(params).toContainText('管理员')
  await expect(params).toContainText('原因')
  await expect(params).not.toContainText('userId')
  await expect(params).not.toContainText(crm.users.admin.id)
  await shot(page, 'r4d-confirm-assign-owner')
})

test.describe('移动端 375', () => {
  test.beforeEach(async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 })
  })

  test('对话页上传附件：显示为附件卡片（不往输入框插路径），只发附件也能发送 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/m/assistant/new')
    const upload = page.locator('[data-action="m-assistant-upload"]')
    await expect(upload).toBeVisible()
    await page.locator('[data-zk="m-assistant-upload-input"]').setInputFiles({
      name: '报价单.csv',
      mimeType: 'text/csv',
      buffer: Buffer.from('a,b\n1,2\n'),
    })
    const cards = page.locator('[data-zk="m-assistant-attachments"] .m-att-card')
    await expect(cards).toHaveCount(1)
    await expect(cards.first()).toContainText('报价单.csv')
    await expect(cards.first()).toHaveAttribute('data-status', 'done')
    await expect(page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])')).toHaveValue('')
    expect(backend.callsOf('platform.assistant.file.upload').at(-1)?.args).toMatchObject({ name: '报价单.csv' })
    await shot(page, 'r4d-mobile-upload-375')
    // 只带附件发送：消息带结构化附件，气泡里显示附件卡片
    await page.locator('[data-action="m-assistant-send"]').click()
    await expect(page.locator('[data-zk="m-chat-user-attachments"]')).toContainText('报价单.csv')
    expect(backend.callsOf('platform.assistant.personal.chat').at(-1)?.args).toMatchObject({
      message: '',
      attachments: [{ path: 'uploads/报价单.csv', name: '报价单.csv' }],
    })
    await expect(page.locator('[data-zk="m-assistant-attachments"]')).toHaveCount(0)
  })

  test('多个附件：显示已选数量与左右滑动提示 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/m/assistant/new')
    await page
      .locator('[data-zk="m-assistant-upload-input"]')
      .setInputFiles(['1', '2', '3'].map((n) => ({ name: `图-${n}.png`, mimeType: 'image/png', buffer: PNG })))
    await expect(page.locator('[data-zk="m-assistant-attachments"] [data-status="done"]')).toHaveCount(3)
    await expect(page.locator('[data-zk="m-attachment-count"]')).toContainText('已选 3 个附件')
    await expect(page.locator('[data-zk="m-attachment-scroll-hint"]')).toContainText('左右滑动查看更多')
  })

  test('助理电脑未开启：没有附件按钮 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { runtimeOff: true })
    await loginAs('sales1')
    await page.goto('/m/assistant/new')
    await expect(page.locator('[data-zk="m-assistant-input"]')).toBeVisible()
    await expect(page.locator('[data-action="m-assistant-upload"]')).toHaveCount(0)
  })

  test('新对话空态在首屏可见，不被自动滚动推走 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/m/assistant/new')
    const empty = page.getByText('还没有对话。说一件要办的事，助理会帮你处理。')
    await expect(empty).toBeVisible()
    const box = await empty.boundingBox()
    expect(box).not.toBeNull()
    expect(box?.y ?? -1).toBeGreaterThanOrEqual(0)
    expect((box?.y ?? 0) + (box?.height ?? 0)).toBeLessThanOrEqual(812)
    expect(await page.evaluate(() => document.scrollingElement?.scrollTop ?? 0)).toBe(0)
  })

  test('应用站点 "问助理"：浮动按钮 → 底部弹层（关于：应用 · 对象）→ 新对话带页面上下文自动发送 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/m/a/crm/objects/customer')
    const fab = page.locator('[data-action="m-site-ask"]')
    await expect(fab).toBeVisible()
    await fab.click()
    const sheet = page.locator('[data-zk="m-site-ask"]')
    await expect(sheet.locator('[data-zk="m-site-ask-about"]')).toContainText('关于：客户关系管理 · 客户')
    await shot(page, 'r4d-mobile-site-ask-375')
    await sheet.locator('[data-zk="m-site-ask-input"] textarea:not([aria-hidden])').fill('本周新增了哪些客户？')
    await sheet.locator('[data-action="m-site-ask-send"]').click()
    await expect(page).toHaveURL(/\/m\/assistant\/c\//)
    await expect.poll(() => backend.callsOf('platform.assistant.personal.chat').length).toBe(1)
    expect(backend.callsOf('platform.assistant.personal.chat')[0]?.args).toMatchObject({
      message: '本周新增了哪些客户？',
      context: { app: 'crm', object: 'customer' },
    })
    await expect(page.locator('[data-zk="m-chat-entry"][data-kind="user"]')).toContainText('本周新增了哪些客户？')
    // 刷新对话页不会重复发送
    await page.reload()
    await expect(page.locator('[data-zk="m-chat-entry"]').first()).toBeVisible()
    expect(backend.callsOf('platform.assistant.personal.chat')).toHaveLength(1)
  })

  test('表单页不显示 "问助理" 浮动按钮（不挡提交栏）@mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context)
    await loginAs('sales1')
    await page.goto('/m/a/crm/objects/customer/new')
    await expect(page.locator('form, [data-zk="m-form"]').first()).toBeVisible()
    await expect(page.locator('[data-action="m-site-ask"]')).toHaveCount(0)
  })
})

test('第二次评审遗留复核（P2-8）：平台管理入口按分组且各有图标与说明；工作室 "高级" 是入口卡片；系统状态与审计页可用 @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin')
  await expect(page.locator('[data-zk="nav-section"]').first()).toBeVisible()
  await expect(page.locator('[data-zk="nav-section"] h2').first()).toHaveText('成员与权限')
  await expect(page.locator('[data-zk="nav-entry"][data-key="roles"]')).toContainText('谁是平台管理员')
  await expect(page.locator('[data-zk="nav-entry"][data-key="settings"]')).not.toContainText('应用名称、外观')
  await shot(page, 'r4d-admin-overview-1440')
  await page.goto('/studio/crm/roles')
  await page.getByRole('menuitem', { name: '高级' }).click()
  await expect(page.locator('[data-zk="nav-entry"]').first()).toBeVisible()
  await shot(page, 'r4d-studio-advanced-1440')
  await page.goto('/admin/system')
  await expect(page.locator('.ant-skeleton')).toHaveCount(0)
  await shot(page, 'r4d-system-status-1440')
  await page.goto('/admin/audit')
  await expect(page.locator('.ant-skeleton')).toHaveCount(0)
  // 能力、结果筛选不是空白框：显示 "全部操作" / "全部结果"
  await expect(page.locator('.ant-select-placeholder', { hasText: '全部操作' })).toBeVisible()
  await expect(page.locator('.ant-select-placeholder', { hasText: '全部结果' })).toBeVisible()
  await shot(page, 'r4d-audit-1440')
})
