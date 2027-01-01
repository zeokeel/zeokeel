// 普通员工的 AI 工作台（第 21.3 节，ADR-203～208；布局按 ADR-220～224 第二版，新布局专项见 83-ai-workbench）：
// 登录落地助理 → 交代一件事（逐字回复、步骤去处、文件下载 / 预览）→ 刷新不丢 → 对话里直接确认 → 阻塞时处理中断的命令 →
// 我的文件 → 应用里 "问助理" 带页面上下文 → 375 宽度单栏 + 抽屉、不横向滚动；管理员仍落地原工作台。
import type { Locator, Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { expectFullyVisible } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

async function send(page: Page, text: string) {
  const input = page.locator('[data-zk="assistant-input"]')
  await expect(input).toBeVisible()
  await expect(input).toHaveValue('')
  await input.fill(text)
  const sendButton = page.locator('[data-action="assistant-send"]')
  await expect(sendButton).toBeEnabled()
  await sendButton.click()
}

test('员工：登录落地助理工作台；交代一件事 → 逐字回复、步骤去处、文件可下载；刷新不丢 @mock', async ({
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
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
  // 应用退为工具：没有托盘；首页为输入框 + 待办条（ADR-222、441）
  await expect(page.locator('[data-zk="assistant-app-tray"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await shot(page, '01-employee-home-1440')

  await send(page, '帮我看看本周的商机')
  await expect(page).toHaveURL(/\/assistant\/c\/[^/]+$/)
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat.locator('[data-zk="chat-user"]')).toHaveText('帮我看看本周的商机')
  // 步骤默认折叠为一行摘要，应用去处仍直接可点（ADR-224）
  await expect(chat.locator('[data-zk="chat-process"]').first()).toContainText('处理过程')
  await expect(chat.locator('[data-action="assistant-open-target"]').first()).toHaveAttribute(
    'href',
    '/a/crm/objects/opportunity',
  )
  await chat.locator('[data-action="assistant-process-toggle"]').first().click()
  await expect(chat.locator('[data-zk="chat-tool"]').first()).toContainText('查询商机')
  await expect(chat).toContainText('本周新增 2 条商机')
  // 结果不重复显示
  await expect(chat.getByText('本周新增 2 条商机', { exact: false })).toHaveCount(1)
  // 文件卡片：下载与预览
  const card = chat.locator('[data-zk="assistant-file-card"]').first()
  await expect(card).toContainText('本周商机.csv')
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    card.locator('[data-action="assistant-file-download"]').click(),
  ])
  expect(download.suggestedFilename()).toBe('本周商机.csv')
  await card.locator('[data-action="assistant-file-preview"]').click()
  // 第六轮（ADR-347）：右侧预览侧栏，CSV 显示为表格
  await expect(page.locator('[data-zk="file-preview-table"]')).toContainText('华东精密')
  await page.keyboard.press('Escape')
  // 没有常驻右栏（ADR-425）：顶栏 "本对话" 打开抽屉，里面有文件与涉及的记录；左栏出现这段对话
  await expect(page.locator('[data-zk="assistant-context-rail"]')).toHaveCount(0)
  await page.locator('[data-zk="shell-pagebar"] [data-action="assistant-open-right"]').click()
  await expect(page.locator('[data-zk="assistant-context-files"]')).toContainText('本周商机.csv')
  // 空间充足时不常驻显示用量（ADR-223）
  await expect(page.locator('[data-zk="assistant-context"] [data-zk="workspace-usage"]')).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(page.locator('[data-zk="assistant-conversation-row"]')).toHaveCount(1)
  // 界面不出现内部标识
  await expect(page.locator('body')).not.toContainText('crm.opportunity.list')
  await shot(page, '02-employee-chat-1440')

  // 刷新：以服务端会话为准重建
  await page.reload()
  await expect(page.locator('[data-zk="chat-user"]')).toHaveText('帮我看看本周的商机')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('本周新增 2 条商机')
})

test('员工：写操作在对话里直接确认，确认后助理继续；阻塞时处理中断的命令 @mock', async ({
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
  await send(page, '帮我新建客户华东精密')
  const confirmCard = page.locator('[data-zk="assistant-confirm-card"]')
  await expect(confirmCard).toBeVisible()
  await expect(confirmCard.locator('[data-action="assistant-confirm-open-page"]')).toHaveAttribute(
    'href',
    /\/confirm\//,
  )
  // 对话顶部提示条 "有 1 件事等你处理 · 定位"（ADR-425）
  await expect(page.locator('[data-zk="assistant-attention"]')).toContainText('有 1 件事等你处理')
  await expect(page.locator('[data-action="assistant-attention-jump"]')).toHaveCount(1)
  // 参数显示业务名称（不显示键名 name）；员工在对话里交代的事，发起方是 "助理"（ADR-217）
  await expect(confirmCard.locator('[data-section="params"]')).toContainText('客户名称')
  await expect(confirmCard.locator('[data-section="params"] td').first()).not.toHaveText('name')
  await expect(confirmCard).toContainText('助理')
  await expect(confirmCard).not.toContainText('浏览器')
  await shot(page, '03-inline-confirm-1440')
  await confirmCard.locator('[data-action="approve"]').click()
  await expect(page.locator('[data-zk="assistant-waiting-resolved"]')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('已新建客户「华东精密」', { timeout: 15_000 })
  await expect(page.locator('[data-action="assistant-attention-jump"]')).toHaveCount(0)

  await page.locator('[data-action="assistant-new-conversation"]').click()
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
  await send(page, '阻塞测试：生成周报')
  const blocked = page.locator('[data-zk="assistant-blocked-card"]')
  await expect(blocked).toBeVisible()
  await expect(blocked.locator('[data-zk="assistant-pending-effect"]')).toContainText('python make_report.py --week')
  await shot(page, '04-blocked-effects-1440')
  await blocked.locator('[data-action="assistant-effect-skip"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('已跳过中断的那一步', { timeout: 15_000 })
})

test('确认卡参数按字段类型显示：选项标签、金额、日期；确认页与对话内一致 @mock', async ({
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
  await send(page, '帮我新建商机华东精密扩容')
  const card = page.locator('[data-zk="assistant-confirm-card"] [data-section="params"]')
  const expectRows = async (rows: Locator) => {
    await expect(rows.locator('tr')).toHaveText([
      /商机名称\s*华东精密扩容/,
      /阶段\s*线索/,
      /预计金额\s*¥120,000\.00/,
      /赢单日期\s*2026-12-31/,
    ])
  }
  await expectRows(card)
  await shot(page, '03b-inline-confirm-formatted-1440')
  const href = await page.locator('[data-action="assistant-confirm-open-page"]').getAttribute('href')
  await page.goto(href ?? '/')
  await expectRows(page.locator('[data-section="params"]'))
  await expect(page.locator('body')).toContainText('助理')
  await shot(page, '03c-confirm-page-formatted-1440')
})

test('我的文件：列出工作区文件、上传、空间用量 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await send(page, '帮我看看本周的商机')
  await expect(page.locator('[data-zk="assistant-file-card"]').first()).toBeVisible()
  await page.locator('[data-action="assistant-files-link"]').click()
  await expect(page).toHaveURL(/\/assistant\/files$/)
  await expect(page.locator('[data-zk="files-row"]')).toHaveCount(1)
  await page.locator('[data-zk="files-upload-input"]').setInputFiles({
    name: '客户名单.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from('华东精密\n远航物流\n'),
  })
  await expect(page.locator('[data-zk="files-row"]')).toHaveCount(2)
  await expect(page.locator('[data-zk="workspace-usage"]')).toBeVisible()
  await shot(page, '05-files-1440')
})

test('应用里 "问助理"：带页面上下文，可去掉；对话进入工作台 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/a/crm/objects/opportunity')
  const open = page.locator('[data-action="ask-assistant"]')
  // 侧栏应用标识行空间有限（第八轮审计）：问助理按钮改为图标按钮，文字进无障碍名称
  await expect(open).toHaveAccessibleName(/问助理/)
  await expect(page.locator('[data-action="ask-data"]')).toHaveCount(0)
  await open.click()
  const drawer = page.locator('[data-zk="ask-assistant-drawer"]')
  await expect(drawer.locator('[data-zk="ask-assistant-chip"][data-key="object"]')).toBeVisible()
  await expect(drawer.locator('[data-action="ask-assistant-example"]')).toHaveCount(3)
  // 抽屉滑入结束后：输入框、发送按钮、示例完整显示在抽屉内（不被右侧截断）
  await expectFullyVisible(page, drawer.locator('[data-zk="assistant-input"]'), drawer)
  await expectFullyVisible(page, drawer.locator('[data-action="assistant-send"]'), drawer)
  for (const ex of await drawer.locator('[data-action="ask-assistant-example"]').all())
    await expectFullyVisible(page, ex, drawer)
  await shot(page, '06-site-ask-assistant-1440')
  await drawer.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await drawer.locator('[data-action="assistant-send"]').click()
  await expect(drawer.locator('[data-zk="chat-user-context"]')).toContainText('商机')
  const call = backend.callsOf('platform.assistant.personal.chat').at(-1)
  expect(call?.args.context).toMatchObject({ app: 'crm', object: 'opportunity' })
  await expect(drawer.locator('[data-action="ask-assistant-open-workbench"]')).toBeVisible()
  await drawer.locator('[data-action="ask-assistant-open-workbench"]').click()
  await expect(page).toHaveURL(/\/assistant\/c\//)
  await expect(page.locator('[data-zk="chat-user"]')).toHaveText('帮我看看本周的商机')
})

test('375 宽度：AI 工作台单栏，会话历史与本对话为抽屉，不横向滚动 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="assistant-left"]')).toHaveCount(0)
  await expect(page.locator('[data-action^="sider-"]')).toBeVisible()
  await noHorizontalScroll(page)
  await send(page, '帮我看看本周的商机')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('本周新增 2 条商机')
  const fileCard = page.locator('[data-zk="assistant-file-card"]').first()
  const fileName = fileCard.locator('[data-action="assistant-file-open"]')
  const [cardBox, nameBox] = [await fileCard.boundingBox(), await fileName.boundingBox()]
  expect(nameBox?.width).toBeGreaterThan((cardBox?.width ?? 0) * 0.45)
  await noHorizontalScroll(page)
  await shot(page, '07-chat-375')
  await page.locator('[data-action^="sider-"]').click()
  await expect(page.locator('[data-zk="assistant-conversation-row"]')).toHaveCount(1)
  await page.keyboard.press('Escape')
  await page.locator('[data-action="assistant-open-right"]').click()
  await expect(page.locator('[data-zk="assistant-context-files"]').last()).toContainText('本周商机.csv')
  await shot(page, '08-context-drawer-375')
})

test('取消工作台：管理员也落地 AI 首页；助理不可用时首页照常、输入框位置说明原因，构建者停在 "构建应用" @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context, { personal: { available: false, reason: 'not_configured' } })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/?view=workbench')
  await expect(page).toHaveURL(/\/assistant$/)
  // 有构建权限：直接是 "构建应用" 模式，可切回 "对话" 看到原因（ADR-440）
  await expect(page.locator('[data-zk="build-composer"], [data-action="configure-ai"]').first()).toBeVisible()
  await page.locator('[data-zk="home-mode"]').getByText('对话').click()
  await expect(page.locator('[data-zk="home-assistant-notice"]')).toContainText('管理员尚未配置 AI 模型')
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await page.context().clearCookies()
  await loginAs('sales1')
  await page.goto('/')
  await expect(page).toHaveURL(/\/assistant$/)
  await expect(page.locator('[data-zk="home-assistant-notice"]')).toContainText('管理员尚未配置 AI 模型')
  await expect(page.locator('[data-zk="home-mode"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  await shot(page, '09-employee-fallback-1440')
})
