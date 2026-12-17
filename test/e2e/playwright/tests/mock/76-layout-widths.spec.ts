// 布局与页面（设计评审 "布局与页面" 项，ADR-135～139）：
//   - 应用站点侧栏：1024 / 1100 / 1280 宽保持展开，菜单文字不截成单字，每项有图标；900 宽折叠为图标栏，悬停显示名称；
//   - 工作室页头：1440 宽停靠 AI 助手后不换行，"发布到正式版" 与应用名在同一行，次要入口收进 "⋯"；
//   - 页头：一屏一个主色按钮，新建按钮写全名；顶栏 "新建应用" 在自带新建入口的页面不显示；
//   - 新建页有页面标题；详情页空字段收起、页头有关键字段摘要；
//   - 375 宽打开桌面版：首页 "开始构建" 不压在示例上，管理表格不竖排。
import type { Locator, Page } from '@playwright/test'
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_LAYOUT_SHOTS

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

/** 两个元素的矩形是否相交。 */
async function overlaps(a: Locator, b: Locator): Promise<boolean> {
  const [x, y] = await Promise.all([a.boundingBox(), b.boundingBox()])
  if (!x || !y) return false
  return x.x < y.x + y.width && y.x < x.x + x.width && x.y < y.y + y.height && y.y < x.y + x.height
}

/** 用户列表：带部门的普通用户（"所属部门""岗位" 列有内容）。 */
function installUsers(backend: MockBackend) {
  const admin = backend.users.get('admin')
  if (!admin) throw new Error('缺少模拟管理员')
  const user = (id: string, username: string, displayName: string) => ({
    id,
    username,
    displayName,
    status: 'active',
    isService: false,
    departments: [{ id: 'd1', name: '华东销售部', isPrimary: true }],
  })
  backend.on('platform.user.list', () => ({
    items: [user(admin.id, 'admin', '管理员'), user('u-3', 'zhang', '张三'), user('u-4', 'li', '李四')],
  }))
}

for (const width of [1024, 1100, 1280]) {
  test(`站点侧栏 ${width} 宽：保持展开，菜单项完整显示且都有图标 @mock`, async ({ page, crm: _crm, loginAs }) => {
    await loginAs('admin')
    await page.setViewportSize({ width, height: 800 })
    await page.goto('/a/crm/objects/customer')
    const sider = page.locator('[data-zk="site-sider"]')
    await expect(sider).toBeVisible()
    await expect(sider).not.toHaveClass(/ant-layout-sider-collapsed/)
    expect((await sider.boundingBox())?.width ?? 0).toBeGreaterThanOrEqual(200)
    const items = sider.locator('.ant-menu-item, .ant-menu-submenu-title')
    expect(await items.count()).toBeGreaterThan(0)
    for (const it of await items.all()) {
      await expect(it.locator('.ant-menu-item-icon')).toHaveCount(1)
      // 文字不被截断：标题区的内容宽度不超过可见宽度，且不是单字
      const r = await it.evaluate((el) => {
        const title = el.querySelector('.ant-menu-title-content') as HTMLElement
        return { text: title.innerText.trim(), sw: title.scrollWidth, cw: title.clientWidth }
      })
      expect(r.text.length, r.text).toBeGreaterThan(1)
      expect(r.sw, r.text).toBeLessThanOrEqual(r.cw + 1)
    }
    await shot(page, `after-site-${width}`)
  })
}

test('站点侧栏 900 宽：统一外壳的侧栏仍常驻（不再折叠为图标栏），菜单项完整文字 @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  await loginAs('admin')
  await page.setViewportSize({ width: 900, height: 800 })
  await page.goto('/a/crm/objects/customer')
  const sider = page.locator('[data-zk="site-sider"]')
  await expect(sider).toBeVisible()
  await expect(sider.locator('.ant-menu-item').first()).toContainText('客户')
  await shot(page, 'after-site-900')
})

test('工作室页头：1440 宽停靠 AI 助手后不换行，"发布到正式版" 仍在同一行，次要入口进 "⋯" @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  backend.on('crm.assistant.chat', () => ({}))
  backend.on('crm.assistant.status', () => ({ configured: true }))
  backend.on('crm.assistant.conversation.list', () => ({ items: [] }))
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/studio/crm')
  await page.waitForLoadState('networkidle')
  const header = page.locator('[data-zk="studio-header"]')
  // 未停靠时页头够宽：次要入口直接显示，"⋯" 隐藏
  await expect(page.locator('[data-action="studio-more"]')).toBeHidden()
  await page.locator('[data-action="open-assistant"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-assistant', 'docked')
  await page.waitForTimeout(400)
  const publish = page.locator('[data-action="go-publish"]')
  await expect(publish).toBeVisible()
  const more = page.locator('[data-action="studio-more"]')
  await expect(more).toBeVisible()
  // 单行：页头高度不超过一行按钮（32）加上下留白，"发布" 与应用图标垂直居中在同一行
  const h = (await header.boundingBox())?.height ?? 0
  expect(h).toBeLessThan(72)
  const [pb, hb] = await Promise.all([publish.boundingBox(), header.boundingBox()])
  expect(pb && hb && pb.y < hb.y + 56).toBe(true)
  expect(pb && hb && pb.x + pb.width <= hb.x + hb.width + 1).toBe(true)
  await shot(page, 'after-studio-assistant-docked')
  // 溢出菜单中有测试版入口
  await more.click()
  await expect(page.locator('[data-action^="overflow-test"]')).toBeVisible()
})

test('用户管理：行内只外露 "编辑"，一屏只有一个主色按钮 "新建用户"；"新建应用" 在侧栏里 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  installUsers(backend)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/users')
  await expect(page.locator('[data-zk="page-header"] h1')).toBeVisible()
  const primary = page.locator('.ant-btn-primary:visible')
  await expect(primary).toHaveCount(1)
  await expect(primary).toHaveText(/新建用户/)
  const firstRow = page.locator('.ant-table-tbody tr.ant-table-row').filter({ hasText: '张三' })
  await expect(firstRow.locator('[data-zk="row-actions"] .ant-btn-link')).toHaveCount(1)
  await expect(firstRow.locator('.ant-btn-dangerous')).toHaveCount(0)
  await shot(page, 'after-admin-users-1440')
  // "新建应用" 不在页面顶部：能用个人助理时在 AI 侧栏 "应用（N）" 弹层底部，否则在侧栏主导航（统一外壳，ADR-424）
  await page.goto('/apps')
  await expect(page.locator('[data-zk="app-sider"] a[href="/new"]')).toBeVisible()
  await expect(page.locator('[data-action="top-new-app"]')).toHaveCount(0)
})

test('平台应用管理：行内没有红色 "删除"，删除在 "更多操作" 菜单里并打开确认对话框 @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/apps')
  const row = page.locator('.ant-table-tbody tr.ant-table-row').first()
  await expect(row).toBeVisible()
  await expect(page.locator('.ant-table-tbody .ant-btn-dangerous')).toHaveCount(0)
  await expect(page.locator('.ant-btn-primary:visible')).toHaveCount(1)
  await shot(page, 'after-admin-apps-1440')
  await row.locator('[data-action="row-more"]').click()
  const del = page.getByRole('menuitem', { name: '删除' })
  await expect(del).toBeVisible()
  await del.click()
  await expect(page.getByRole('dialog')).toBeVisible()
})

test('通知中心与通知设置：标题在卡片外（PageHeader） @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  for (const path of ['/me/notifications', '/me/notification-settings']) {
    await page.goto(path)
    await expect(page.locator('main [data-zk="page-header"] h1')).toBeVisible()
    await expect(page.locator('main .ant-card-head-title')).toHaveCount(0)
  }
})

const opportunityId = (crm: CrmScenario, name: string) =>
  [...crm.table('opportunity').values()].find((r) => r.name === name)?.id as string

test('新建页有页面标题；详情页头有关键字段摘要，空字段默认收起 @mock', async ({ page, crm, loginAs }) => {
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/objects/customer/new')
  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('新建客户')
  await expect(page.locator('[data-zk="page-header"] .ant-breadcrumb')).toContainText('客户')
  await shot(page, 'after-site-new')

  await page.goto(`/a/crm/objects/opportunity/${opportunityId(crm, '甲公司扩容')}`)
  await expect(page.locator('[data-zk="page-header"] h1')).toContainText('甲公司扩容')
  await expect(page.locator('[data-zk="detail-highlights"]')).toBeVisible()
  const fields = page.locator('[data-zk="detail-fields"]').first()
  await expect(fields.locator('.ant-descriptions-bordered')).toHaveCount(0)
  const toggle = fields.locator('[data-action="toggle-empty-fields"]')
  await expect(toggle).toHaveText(/另有 \d+ 个空字段/)
  await expect(fields).not.toContainText('—')
  await shot(page, 'after-site-detail')
  await toggle.click()
  await expect(toggle).toHaveText('收起空字段')
  await expect(fields).toContainText('—')

  await page.goto(`/a/crm/objects/opportunity/${opportunityId(crm, '甲公司扩容')}/edit`)
  await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('编辑：甲公司扩容')
})

test.describe('375 宽打开桌面版 @mock', () => {
  test.use({ viewport: { width: 375, height: 812 } })

  test('首页："开始构建" 不压在示例描述上，示例不超出描述框 @mock', async ({ page, backend, loginAs }) => {
    backend.on('platform.assistant.status', () => ({ configured: true }))
    await loginAs('admin')
    await page.goto('/')
    // 取消工作台后首页为 AI 首页（ADR-440），构建入口在输入框的 "构建应用" 模式
    await page.locator('[data-zk="home-mode"]').getByText('构建应用').click()
    const start = page.getByRole('button', { name: /开始构建/ })
    await expect(start).toBeVisible()
    const chips = page.locator('.zk-composer .zk-chip')
    expect(await chips.count()).toBeGreaterThan(0)
    const box = await page.locator('.zk-composer').boundingBox()
    for (const c of await chips.all()) {
      expect(await overlaps(start, c)).toBe(false)
      const b = await c.boundingBox()
      expect(b && box && b.x + b.width <= box.x + box.width + 1).toBe(true)
    }
    await shot(page, 'after-home-375')
  })

  test('用户管理：表格横向滚动，表头与单元格不竖排 @mock', async ({ page, backend, loginAs }) => {
    installUsers(backend)
    await loginAs('admin')
    await page.goto('/admin/users')
    await expect(page.locator('.ant-table-tbody tr.ant-table-row').first()).toBeVisible()
    const tall = await page.evaluate(() =>
      [...document.querySelectorAll<HTMLElement>('.ant-table-thead th, .ant-table-tbody td')]
        .filter((el) => el.getBoundingClientRect().height > 64)
        .map((el) => (el.textContent ?? '').trim().slice(0, 10)),
    )
    expect(tall).toEqual([])
    await shot(page, 'after-admin-users-375')
  })
})
