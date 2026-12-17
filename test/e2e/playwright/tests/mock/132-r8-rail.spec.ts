// 第八轮 r8rail（ADR-424～426）：全站一套左侧栏、没有顶部 header；桌面、窄屏抽屉、375、深色自查截图。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR ?? 'test-results/r8rail'

async function shot(page: Page, name: string) {
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function noHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

const dark = () => ({ preferences: { theme: 'dark', 'assistant.onboarding': 'done' } })

test('桌面 1440：AI、我的应用、管理后台、个人设置、业务应用都是同一侧栏，没有 header @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  const side = page.locator('[data-zk="app-sider"]')
  const dock = side.locator('[data-zk="sidebar-dock"]')
  for (const [path, name] of [
    ['/assistant', 'rail-01-ai-1440'],
    ['/apps', 'rail-02-apps-1440'],
    ['/admin/users', 'rail-03-admin-1440'],
    ['/me/security', 'rail-04-me-1440'],
    ['/a/crm', 'rail-05-site-1440'],
  ] as const) {
    await page.goto(path)
    await expect(side.locator('[data-zk="sidebar-search"]')).toBeVisible()
    await expect(dock.locator('[data-action="user-menu"]')).toBeVisible()
    await expect(dock.locator('[data-action="notification-bell"]')).toBeVisible()
    await expect(dock.locator('[data-action="admin-entry"]')).toBeVisible()
    await expect(page.locator('header:not(main header)')).toHaveCount(0)
    if (path !== '/assistant')
      await expect(side.locator('[data-action="back-to-ai"]')).toHaveCount(path === '/apps' ? 0 : 1)
    await noHorizontalScroll(page)
    await shot(page, name)
  }
  // 侧栏只有一个搜索：全局搜索里单独一组 "对话"，点开进入该对话；"新对话" 占满整行
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我看看本周的商机')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page).toHaveURL(/\/assistant\/c\//)
  const conv = new URL(page.url()).pathname
  await page.goto('/apps')
  await expect(side.locator('[data-action="assistant-search-toggle"]')).toHaveCount(0)
  await expect(side.getByRole('searchbox')).toHaveCount(1)
  await side.getByRole('searchbox').fill('商机')
  const hitConv = page.locator('[data-zk="search-conversation"]').first()
  await expect(hitConv).toBeVisible()
  await expect(page.locator('.ant-select-item-group', { hasText: '对话' })).toBeVisible()
  await shot(page, 'rail-08-search-conversations-1440')
  await hitConv.click()
  await expect(page).toHaveURL(new RegExp(`${conv}$`))
  await page.goto('/a/crm')

  // 业务应用：侧栏中部是返回 AI、应用标识与应用导航
  await expect(side.locator('[data-zk="site-app-head"]')).toBeVisible()
  await expect(side.locator('[data-zk="site-sider"] .ant-menu-item').first()).toBeVisible()
  // 个人菜单在底部向上弹出：个人设置、外观、退出
  await dock.locator('[data-action="user-menu"]').click()
  const menu = page.locator('.ant-dropdown:visible [role="menu"]').first()
  await expect(menu.getByRole('menuitem', { name: '退出登录' })).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: /外观/ })).toBeVisible()
  await shot(page, 'rail-06-user-menu-1440')
  await page.keyboard.press('Escape')
  // 通知铃
  await dock.locator('[data-action="notification-bell"]').click()
  await expect(page.locator('.ant-popover:visible')).toBeVisible()
  await shot(page, 'rail-07-bell-1440')
})

test('窄屏 820 与 375：抽屉里有搜索、导航、头像、任务、通知；深色模式 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await loginAs('admin')
  for (const [w, tag] of [
    [820, '820'],
    [375, '375'],
  ] as const) {
    await page.setViewportSize({ width: w, height: w === 375 ? 812 : 1000 })
    await page.goto('/admin/users')
    await expect(page.locator('[data-zk="app-sider"]')).toHaveCount(0)
    await expect(page.locator('[data-zk="shell-pagebar"] [data-action="sider-drawer"]')).toBeVisible()
    await noHorizontalScroll(page)
    await shot(page, `rail-10-admin-${tag}`)
    await page.locator('[data-action="sider-drawer"]').click()
    const drawer = page.locator('.zk-shell-drawer')
    await expect(drawer.locator('[data-zk="sidebar-search"]')).toBeVisible()
    await expect(drawer.locator('[data-zk="admin-nav"]')).toBeVisible()
    for (const a of ['user-menu', 'admin-entry', 'task-center', 'notification-bell'])
      await expect(drawer.locator(`[data-zk="sidebar-dock"] [data-action="${a}"]`)).toBeVisible()
    await shot(page, `rail-11-admin-drawer-${tag}`)
    await drawer.locator('[data-action="back-to-ai"]').click()
    await expect(page).toHaveURL(/\/assistant$/)
    await expect(page.locator('.ant-drawer-open')).toHaveCount(0)
  }

  backend.on('platform.ui.preferences.get', dark)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/apps')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await expect(page.locator('[data-zk="app-sider"] [data-zk="sidebar-dock"]')).toBeVisible()
  await shot(page, 'rail-20-apps-dark-1440')
  await page.goto('/admin/users')
  await expect(page.locator('[data-zk="app-sider"] [data-zk="admin-nav"]')).toBeVisible()
  await expect(page.locator('[data-zk="page-header"]').first()).toBeVisible()
  await shot(page, 'rail-21-admin-dark-1440')
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto('/a/crm')
  await page.locator('[data-action="sider-drawer"]').click()
  await expect(page.locator('.zk-shell-drawer [data-zk="site-sider"]')).toBeVisible()
  await shot(page, 'rail-22-site-drawer-dark-375')
})
