// 待我处理与通知去处（ADR-244～247）：助理等员工时顶栏 "N 件待我处理" 打开抽屉，分组直达对话里的任务卡片
// （?task= 定位并高亮）与确认页；/todo 顶部同样分组；通知按页面链接（以及旧通知按类别推断）都能点到处理处。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()
const later = (min: number) => new Date(Date.now() + min * 60_000).toISOString()

test('助理等我确认：顶栏胶囊 → 待我处理抽屉 → 对话任务卡片；/todo 分组；通知直达 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const waiting: Array<Record<string, unknown>> = []
  const confirmations = [
    {
      id: 'cf-1',
      title: '在客户关系管理里删除客户',
      clientName: 'Claude 桌面版',
      source: 'client',
      risk: 'high',
      createdAt: ago(3),
      expiresAt: later(480),
    },
  ]
  backend.on('platform.me.pending', () => ({
    total: waiting.length + confirmations.length + 1,
    assistant: { count: waiting.length, items: waiting },
    confirmations: { count: confirmations.length, items: confirmations },
    todos: { count: 1, approvals: 1, items: [] },
    browser: { count: 0 },
  }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户华东精密')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible({ timeout: 15_000 })
  const conversation = decodeURIComponent(new URL(page.url()).pathname.split('/').pop() ?? '')
  const task = await page.locator('[data-task]').last().getAttribute('data-task')
  expect(task).toBeTruthy()
  waiting.push({
    conversationId: conversation,
    taskId: task,
    conversationTitle: '帮我新建客户华东精密',
    kind: 'confirm',
    title: '助理需要你确认：在客户关系管理里新建客户',
    since: ago(1),
    expiresAt: later(479),
  })

  // 回到首页：待办条 "助理等我回复" = 对话在等你 + 待你确认，直达待我处理（ADR-441）
  await page.goto('/assistant')
  const waitingTile = page.locator('[data-zk="home-todo-tile"][data-key="assistant"]')
  await expect(waitingTile).toHaveAttribute('href', '/todo')
  await expect(waitingTile.locator('.zk-home-num')).toHaveText('2')
  await shot(page, 'pending-01-home-hint')

  await page.goto('/assistant/c/' + encodeURIComponent(conversation))
  const pill = page.locator('[data-zk="ai-pending-pill"]')
  await expect(pill).toContainText('待办')
  await expect(pill).toHaveAccessibleName('待办：3 件待我处理')
  await expect(pill.locator('[data-zk="ai-pending-count"]')).toHaveText('3')
  await pill.click()
  const drawer = page.getByRole('dialog', { name: '待我处理' })
  await expect(drawer).toBeVisible()
  await expect(drawer.locator('[data-zk="pending-assistant-item"]')).toContainText(
    '助理需要你确认：在客户关系管理里新建客户',
  )
  await expect(drawer.locator('[data-zk="pending-confirmation-item"]')).toContainText('来自 Claude 桌面版')
  await expect(drawer).not.toContainText('platform.')
  await page.waitForTimeout(400) // 抽屉滑入动画结束再截图
  await shot(page, 'pending-02-drawer')
  await drawer.locator('[data-zk="pending-assistant-item"] [data-action="pending-go"]').click()
  await expect(drawer).toBeHidden()
  await expect(page).toHaveURL(new RegExp(`\\?task=${task}$`))
  await expect(page.locator(`[data-task="${task}"]`).last()).toBeInViewport()

  // /todo：顶部 "助理在等你" 与 "待你确认"，确认项进入确认页
  await page.goto('/todo')
  await expect(page.getByRole('heading', { name: '待我处理' }).first()).toBeVisible()
  const groups = page.locator('[data-zk="todo-pending"]')
  await expect(groups.getByRole('region', { name: '助理在等你' })).toBeVisible()
  await expect(groups.getByRole('region', { name: '待你确认' })).toContainText('在客户关系管理里删除客户')
  await shot(page, 'pending-03-todo')
  await groups.locator('[data-zk="pending-confirmation-item"] [data-action="pending-go"]').click()
  await expect(page).toHaveURL(/\/confirm\/cf-1$/)
})

test('通知去处：助理等待通知进入对话卡片，计费告警进入用量页，旧通知按类别推断 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const notes = [
    {
      id: 'n1',
      appKey: null,
      kind: 'agent_waiting',
      title: '助理需要你确认：在客户关系管理里新建客户',
      body: null,
      link: { page: 'assistant', conversation: 'c-1', task: 't-1' },
      readAt: null,
    },
    {
      id: 'n2',
      appKey: null,
      kind: 'system',
      title: '本月 AI 用量已达预算的 80%',
      body: null,
      link: { page: 'me_usage' },
      readAt: null,
    },
    {
      id: 'n3',
      appKey: null,
      kind: 'agent_task',
      title: '任务已完成：整理客户名单',
      body: null,
      link: null,
      readAt: null,
    },
  ].map((n) => ({ ...n, createdAt: ago(5) }))
  backend.on('platform.notification.list', () => ({ items: notes, unreadCount: notes.length }))
  backend.on('platform.notification.count', () => ({
    unread: notes.length,
    byKind: { agent_waiting: 1, system: 1, agent_task: 1 },
  }))
  await loginAs('sales1')
  await page.goto('/me/notifications')
  await expect(page.getByRole('tab', { name: /助理在等你/ })).toContainText('1')
  await expect(page.getByRole('link', { name: /助理需要你确认/ })).toHaveAttribute('href', '/assistant/c/c-1?task=t-1')
  await expect(page.getByRole('link', { name: /AI 用量/ })).toHaveAttribute('href', '/me/usage')
  await expect(page.getByRole('link', { name: /任务已完成/ })).toHaveAttribute('href', '/assistant')
  await shot(page, 'pending-04-notifications')
})
