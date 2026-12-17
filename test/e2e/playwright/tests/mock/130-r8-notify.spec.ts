// 通知整行可点（第八轮 r8notify，ADR-428）：点整行直达处理处并自动标为已读；顶栏弹层点开后关闭；
// 没有去处的通知点一下标为已读；手机上整行点开，只在电脑上有的页面提示去电脑处理。
import { expect, mockTest as test } from '../../support/fixtures.ts'

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()

function notes() {
  return [
    {
      id: 'n1',
      appKey: null,
      kind: 'system',
      title: '本月 AI 用量已达预算的 80%',
      body: '可以在用量页查看明细',
      link: { page: 'me_usage' },
      readAt: null,
    },
    {
      id: 'n2',
      appKey: null,
      kind: 'automation',
      title: '日报已生成',
      body: null,
      link: null,
      readAt: null,
    },
    {
      id: 'n3',
      appKey: null,
      kind: 'agent_waiting',
      title: '助理需要你确认：在客户关系管理里新建客户',
      body: null,
      link: { page: 'assistant', conversation: 'c-1', task: 't-1' },
      readAt: null,
    },
  ].map((n) => ({ ...n, createdAt: ago(5) }))
}

test('通知中心：点整行（正文处）直达并标为已读；没有去处的点一下标为已读 @mock', async ({ page, backend, loginAs }) => {
  const items = notes()
  backend.on('platform.notification.list', () => ({ items, unreadCount: items.length }))
  backend.on('platform.notification.count', () => ({
    unread: 3,
    byKind: { system: 1, automation: 1, agent_waiting: 1 },
  }))
  backend.on('platform.notification.mark_read', () => ({ updated: 1 }))
  await loginAs('sales1')
  await page.goto('/me/notifications')

  // 没有去处：整行是按钮，点一下标为已读、不跳转
  await page.locator('[data-action="read-notification"]', { hasText: '日报已生成' }).click()
  await expect
    .poll(() => backend.callsOf('platform.notification.mark_read').map((c) => c.args.ids))
    .toContainEqual(['n2'])
  await expect(page).toHaveURL(/\/me\/notifications$/)

  // 有去处：点正文（不是标题）也能直达，并自动标为已读
  await page.getByText('可以在用量页查看明细').click()
  await expect(page).toHaveURL(/\/me\/usage$/)
  await expect
    .poll(() => backend.callsOf('platform.notification.mark_read').map((c) => c.args.ids))
    .toContainEqual(['n1'])
})

test('侧栏通知弹层：点整行直达对话卡片并关闭弹层 @mock', async ({ page, backend, loginAs }) => {
  const items = notes()
  backend.on('platform.notification.list', () => ({ items, unreadCount: items.length }))
  backend.on('platform.notification.count', () => ({
    unread: 3,
    byKind: { system: 1, automation: 1, agent_waiting: 1 },
  }))
  backend.on('platform.notification.mark_read', () => ({ updated: 1 }))
  await loginAs('sales1')
  await page.goto('/me/usage')
  await page.getByRole('button', { name: /^通知/ }).first().click()
  // 弹层里也有一行正文，标题不被挤成一字一行（r8 复走查）
  const body = page.locator('.zk-notice-body:visible', { hasText: '可以在用量页查看明细' })
  await expect(body).toBeVisible()
  const title = page.locator('.zk-notice-title:visible', { hasText: '助理需要你确认' })
  // 弹层有缩放动画，先等宽度稳定；标题至少要有可读宽度，不能挤成一字一行
  await expect.poll(async () => (await title.boundingBox())?.width ?? 0).toBeGreaterThan(140)
  if (process.env.ZEOKEEL_E2E_SHOTS_DIR)
    await page.screenshot({ path: `${process.env.ZEOKEEL_E2E_SHOTS_DIR}/r8rw-bell-popover.png` })
  const row = page.locator('[data-action="open-notification"]', { hasText: '助理需要你确认' })
  await expect(row).toHaveAttribute('href', '/assistant/c/c-1?task=t-1')
  await row.click()
  await expect(page).toHaveURL(/\/assistant\/c\/c-1\?task=t-1$/)
  // 全站一套外壳（ADR-424）：跳转后铃铛不重建，弹层关闭后内容留在 DOM 中但不可见
  await expect(page.locator('[data-action="open-notification"]:visible')).toHaveCount(0)
  await expect
    .poll(() => backend.callsOf('platform.notification.mark_read').map((c) => c.args.ids))
    .toContainEqual(['n3'])
})

test('手机通知：整行点开直达；电脑上才有的页面提示去电脑并标为已读 @mock', async ({ page, backend, loginAs }) => {
  const items = notes()
  backend.on('platform.notification.list', () => ({ items, unreadCount: items.length }))
  backend.on('platform.notification.count', () => ({
    unread: 3,
    byKind: { system: 1, automation: 1, agent_waiting: 1 },
  }))
  backend.on('platform.notification.mark_read', () => ({ updated: 1 }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/notifications')
  await page.getByText('本月 AI 用量已达预算的 80%').click()
  await expect(page.getByText('这条通知需要在电脑上打开处理')).toBeVisible()
  await expect(page).toHaveURL(/\/m\/notifications$/)
  await expect
    .poll(() => backend.callsOf('platform.notification.mark_read').map((c) => c.args.ids))
    .toContainEqual(['n1'])
  await page.getByText('助理需要你确认：在客户关系管理里新建客户').click()
  await expect(page).toHaveURL(/\/m\/assistant\/c\/c-1\?task=t-1$/)
})
