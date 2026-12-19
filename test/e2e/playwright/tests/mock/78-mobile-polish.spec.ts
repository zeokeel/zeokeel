// 移动端细节（第 12.6 节、ADR-145~147）：应用列表带应用图标；详情底栏 "编辑" 为主按钮、"更多操作" 为次要；
// 错误 / 空状态统一线稿插画（不出现 antd-mobile 默认彩色插画）；看板空分组只显示简洁占位、整板为空时显示整体空态；
// "我的" 页为头像卡片 + 分组设置 + 底部退出；暗色主题跟随个人偏好（light / dark / system）。
// ZEOKEEL_E2E_SHOTS_DIR 设置时把 375×812 截图存到该目录（前后对比用）。
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import type { Page } from '@playwright/test'
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
async function shot(page: Page, name: string) {
  if (!SHOTS) return
  mkdirSync(SHOTS, { recursive: true })
  await page.screenshot({ path: join(SHOTS, `${name}.png`) })
}

test.beforeEach(async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 })
})

const customerId = (crm: CrmScenario, name: string) =>
  [...crm.table('customer').values()].find((r) => r.name === name)?.id as string

/** 商机看板视图；rows 决定查询结果（按 stage 过滤），aggregate 按阶段计数。 */
function withBoard(backend: MockBackend, crm: CrmScenario, empty: boolean) {
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Record<string, unknown>
    return {
      ...m,
      etag: '"board"',
      views: {
        ...(m.views as object),
        board: {
          title: '商机看板',
          spec: { object: 'opportunity', type: 'kanban', kanban: { groupBy: 'stage', card: ['name'] } },
        },
      },
    }
  })
  const stageOf = (f: unknown): string | undefined => {
    if (!f || typeof f !== 'object') return undefined
    const n = f as { field?: string; op?: string; value?: unknown; and?: unknown[] }
    if (n.and) return n.and.map(stageOf).find((x) => x !== undefined)
    return n.field === 'stage' && n.op === 'eq' ? String(n.value) : undefined
  }
  const rows = (a: Record<string, unknown>) => {
    if (empty) return []
    const s = stageOf(a.filter)
    return [...crm.table('opportunity').values()].filter((r) => s === undefined || r.stage === s)
  }
  backend.on('crm.opportunity.query', (a) => ({ items: rows(a), hasMore: false, nextCursor: null }))
  backend.on('crm.opportunity.aggregate', (a) => {
    const by = new Map<string, number>()
    for (const r of rows(a)) by.set(String(r.stage), (by.get(String(r.stage)) ?? 0) + 1)
    return { items: [...by].map(([stage, n]) => ({ stage, n })) }
  })
}

test('移动端我的应用：每个应用带应用图标（品牌色底块 + 首字或图标） @mock', async ({ page, crm: _crm, loginAs }) => {
  await loginAs('admin')
  await page.goto('/m/')
  await expect(page.locator('.adm-list-item').first()).toBeVisible()
  await shot(page, 'm-apps')
  const items = page.locator('[data-app-key]')
  await expect(items.first()).toBeVisible()
  const n = await items.count()
  await expect(page.locator('[data-app-key] [data-zk="app-icon"], [data-app-key] img')).toHaveCount(n)
})

test('移动端详情底栏："编辑" 是主按钮，"更多操作" 是次要按钮 @mock', async ({ page, crm, loginAs }) => {
  await loginAs('admin')
  await page.goto(`/m/a/crm/objects/customer/${customerId(crm, '甲公司')}`)
  const edit = page.locator('.m-footer [data-action="edit"]')
  await expect(edit).toBeVisible()
  await shot(page, 'm-detail')
  await expect(edit).toHaveClass(/adm-button-primary/)
  const more = page.locator('.m-footer [data-action="transitions"]')
  await expect(more).toBeVisible()
  await expect(more).not.toHaveClass(/adm-button-primary/)
  // 主按钮在右侧（拇指区）
  const eb = await edit.boundingBox()
  const mb = await more.boundingBox()
  expect((eb?.x ?? 0) > (mb?.x ?? 0)).toBe(true)
})

test('移动端 "找不到这个应用" 与加载失败：线稿插画，不出现 antd-mobile 默认插画 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await loginAs('admin')
  await page.goto('/m/a/nosuchapp')
  const empty = page.locator('[data-zk="empty"]')
  await expect(empty).toContainText('找不到这个应用')
  await shot(page, 'm-app-404')
  await expect(page.locator('.adm-error-block')).toHaveCount(0)
  await expect(empty.locator('svg')).toHaveCount(1)
  await expect(empty.getByRole('button', { name: '回到我的应用' })).toBeVisible()

  backend.on('crm.customer.query', () => {
    throw new Error('ERROR: boom')
  })
  await page.goto('/m/a/crm/objects/customer')
  const err = page.locator('[data-zk="empty"][data-state="error"]')
  await expect(err).toContainText('平台内部错误')
  await shot(page, 'm-list-error')
  await expect(page.locator('.adm-error-block')).toHaveCount(0)
})

test('移动端看板：整板为空时显示整体空态，不逐组写 "该分组没有记录" @mock', async ({ page, backend, crm, loginAs }) => {
  withBoard(backend, crm, true)
  await loginAs('admin')
  await page.goto('/m/a/crm/views/board')
  const empty = page.locator('[data-zk="empty"]')
  await expect(empty).toContainText('还没有商机')
  await shot(page, 'm-kanban-empty')
  await expect(page.getByText('该分组没有记录')).toHaveCount(0)
  await expect(page.locator('.m-kanban-head')).toHaveCount(0)
})

test('移动端看板：有记录时空分组折叠、只显示 "0 条"，不写长句 @mock', async ({ page, backend, crm, loginAs }) => {
  withBoard(backend, crm, false)
  await loginAs('admin')
  await page.goto('/m/a/crm/views/board')
  await expect(page.locator('[data-group-list="lead"] .m-card')).toHaveCount(2)
  await shot(page, 'm-kanban')
  const won = page.locator('.m-kanban-head[data-group="won"]')
  await expect(won).toContainText('0 条')
  await expect(won).toHaveAttribute('data-empty', 'true')
  await expect(page.getByText('该分组没有记录')).toHaveCount(0)
  // 空分组默认折叠：分组下没有展开的内容
  await expect(page.locator('[data-group-list="won"]')).toBeHidden()
})

test('移动端 "我的"：头像卡片（姓名、账号、部门），设置分组，退出登录在最下方 @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  await loginAs('admin')
  await page.goto('/m/me')
  const profile = page.locator('[data-zk="me-profile"]')
  await expect(profile).toBeVisible()
  await shot(page, 'm-me')
  await expect(profile.locator('[data-zk="me-avatar"]')).toBeVisible()
  await expect(profile).toContainText('总部')
  await expect(page.locator('[data-zk="me-settings"]')).toContainText('通知设置')
  await expect(page.locator('[data-zk="me-more"]')).toContainText('外观')
  // 退出登录在所有分组之后
  const logout = page.locator('[data-action="logout"]')
  const more = await page.locator('[data-zk="me-more"]').boundingBox()
  const lb = await logout.boundingBox()
  expect((lb?.y ?? 0) > (more?.y ?? 0)).toBe(true)
})

test('移动端暗色：偏好 theme=dark 时整站切换暗色；在 "我的 → 外观" 中切换并保存 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  await loginAs('admin')
  await page.goto('/m/me')
  await expect(page.locator('[data-zk="me-profile"]')).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'light')
  await page.locator('[data-action="appearance"]').click()
  await page.locator('.adm-action-sheet-button-item').filter({ hasText: '深色' }).click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  expect(backend.callsOf('platform.ui.preferences.set').at(-1)?.args).toEqual({ key: 'theme', value: 'dark' })
  // 液态玻璃开启时 body 透明、页面底色在 <html> 上（第 12.10.7 节，ADR-478）：取实际铺底的那一层
  const bg = await page.evaluate(() => {
    const body = getComputedStyle(document.body).backgroundColor
    return body === 'rgba(0, 0, 0, 0)' ? getComputedStyle(document.documentElement).backgroundColor : body
  })
  expect(bg).toBe('rgb(15, 17, 21)')
  await shot(page, 'm-me-dark')

  await page.goto('/m/')
  await expect(page.locator('[data-app-key]').first()).toBeVisible()
  await shot(page, 'm-apps-dark')
  await page.goto(`/m/a/crm/objects/customer/${customerId(crm, '甲公司')}`)
  await expect(page.locator('.m-footer [data-action="edit"]')).toBeVisible()
  // 应用站点沿用暗色（品牌主色向白色提亮），卡片不是白底
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  const card = await page.evaluate(() => {
    const el = document.querySelector('.m-footer')
    return el ? getComputedStyle(el).backgroundColor : ''
  })
  expect(card).not.toBe('rgb(255, 255, 255)')
  await shot(page, 'm-detail-dark')
})
