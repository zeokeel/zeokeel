// 加载、错误、空状态与业务化文案（ADR-130~134）：
// 列表接口 500 时错误优先并可重试；4xx 不重试（不再等约 7 秒骨架屏）；"应用不存在" 与 "无权限" 分开；
// 测试版尚未创建时管理员看到 "去创建测试版"；旧格式的后台任务失败通知显示业务化文本；AI 构建页有引导性的空对话。
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('列表接口 500：只显示错误与重试，不同时显示 "还没有客户 · 新建客户"；重试后恢复 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  let broken = true
  const ok = backend.caps.get('crm.customer.query')
  backend.on('crm.customer.query', (a, ctx) => {
    if (broken) throw new Error('ERROR: column t.kind does not exist (SQLSTATE 42703)')
    return typeof ok?.handler === 'function' ? ok.handler(a, ctx) : { items: [], hasMore: false }
  })
  await loginAs('admin')
  await page.goto('/a/crm/objects/customer')
  const main = page.locator('main')
  await expect(main.getByText(/平台内部错误，已记录/)).toBeVisible()
  await expect(main.locator('[data-action="retry"]')).toBeVisible()
  await expect(main.getByText('还没有客户')).toHaveCount(0)
  await expect(main.locator('[data-action="empty-create"]')).toHaveCount(0)
  await expect(page.getByText('SQLSTATE')).toHaveCount(0)
  // 错误只显示一处
  await expect(main.getByText(/平台内部错误/)).toHaveCount(1)

  broken = false
  await main.locator('[data-action="retry"]').click()
  await expect(main.getByText(/平台内部错误/)).toHaveCount(0)
})

test('应用不存在：立即显示 "找不到这个应用"（4xx 不重试），不说 "没有权限" @mock', async ({ page, backend, loginAs }) => {
  await loginAs('admin')
  const t0 = Date.now()
  await page.goto('/a/nosuchapp')
  const status = page.locator('[data-zk="site-status"]')
  await expect(status).toHaveAttribute('data-status', 'not_found')
  await expect(status).toContainText('找不到这个应用')
  await expect(status).not.toContainText('没有访问该应用的权限')
  await expect(status).not.toContainText('nosuchapp')
  expect(Date.now() - t0).toBeLessThan(5000)
  // 4xx 只请求一次
  expect(backend.calls.filter((c) => c.capability === 'nosuchapp.ui.manifest')).toHaveLength(1)
})

test('测试版尚未创建：应用管理员看到 "测试版尚未创建" 与 "去创建测试版" @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  await loginAs('admin')
  // 测试版能力分区未加载：以测试版调用 ui.manifest 返回 "能力不存在"
  await page.route(/\/api\/call\/crm\.ui\.manifest/, async (route) => {
    if (route.request().headers()['zeokeel-env'] !== 'test') return route.fallback()
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({
        code: 'not_found',
        message: '能力 crm.ui.manifest 不存在',
        retryable: false,
        details: { reason: 'capability_not_found' },
      }),
    })
  })
  await page.goto('/t/crm')
  const status = page.locator('[data-zk="site-status"]')
  await expect(status).toHaveAttribute('data-status', 'test_missing')
  await expect(status).toContainText('测试版尚未创建')
  await expect(status).not.toContainText('你不是该应用测试版的成员')
  await status.getByRole('link', { name: '去创建测试版' }).click()
  await expect(page).toHaveURL(/\/studio\/crm\/test$/)
})

test('旧格式的后台任务失败通知：显示业务化标题与说明，不显示内部任务名与 SQL 原文 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  backend.on('platform.notification.list', () => ({
    items: [
      {
        id: 'n-legacy',
        appKey: 'asset',
        kind: 'system',
        title: '后台任务失败：system.task',
        body: 'asset@test: ERROR: column t.kind does not exist (SQLSTATE 42703)',
        link: null,
        readAt: null,
        createdAt: new Date().toISOString(),
      },
    ],
    hasMore: false,
  }))
  await loginAs('admin')
  await page.goto('/me/notifications')
  const main = page.locator('main')
  await expect(main.getByText('后台任务执行失败：系统定时维护')).toBeVisible()
  await expect(main.getByText(/应用 asset（测试版）的后台任务没有完成/)).toBeVisible()
  await expect(main.getByText('system.task')).toHaveCount(0)
  await expect(main.getByText(/SQLSTATE/)).toHaveCount(0)
})

test('AI 构建页：空对话给出能力说明与按对象生成的示例，点击填入输入框 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  backend.on('crm.assistant.chat', () => ({}))
  backend.on('crm.assistant.status', () => ({ configured: true }))
  backend.on('crm.assistant.conversation.list', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/studio/crm/build')
  const empty = page.locator('[data-zk="build-empty"]')
  await expect(empty).toContainText('告诉 AI 你想怎么改这个应用')
  const chips = empty.locator('.zk-chip')
  await expect(chips).toHaveCount(4)
  const text = (await chips.first().innerText()).trim()
  await chips.first().click()
  const input = page.locator('[data-page="studio-build"] textarea')
  await expect(input).toHaveValue(text)
  await expect(input).toBeFocused()
})
