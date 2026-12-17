// 桌面端打磨（设计评审第二轮，ADR-140）：
//   - 暗色：页面背景（html / body）跟随主题，不留白底；
//   - 1024 宽：固定的 "操作" 列始终带分隔阴影，表头不换行，前一列不显得被压住；
//   - 375 宽：工作室页头不横向溢出（应用名截断，"发布" 收进 "⋯"）；
//   - 列表页头只有一个主按钮，导入 / 导出 / 最近删除在 "更多" 里；站点设置整行可点编辑。
import type { Page } from '@playwright/test'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_LAYOUT_SHOTS

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

/** 计算样式里的 rgb 背景色的相对亮度（0 黑 – 1 白）。 */
async function bgLuminance(page: Page, selector: 'html' | 'body'): Promise<number> {
  const bg = await page.evaluate(
    (s) => getComputedStyle(document.querySelector(s) as Element).backgroundColor,
    selector,
  )
  const [r, g, b] = (bg.match(/[\d.]+/g) ?? ['255', '255', '255']).map(Number)
  return (0.2126 * (r ?? 255) + 0.7152 * (g ?? 255) + 0.0722 * (b ?? 255)) / 255
}

test('暗色主题：页面背景跟随主题（html / body 都是深色） @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await loginAs('admin')
  await page.setViewportSize({ width: 1280, height: 800 })
  for (const path of ['/', '/a/crm/objects/customer']) {
    await page.goto(path)
    await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
    await page.waitForLoadState('networkidle')
    expect(await bgLuminance(page, 'html')).toBeLessThan(0.2)
    expect(await bgLuminance(page, 'body')).toBeLessThan(0.2)
  }
  await shot(page, 'after-dark-site-list')
})

test('1024 宽站点列表：固定 "操作" 列带分隔阴影，表头单行，页头只有一个主按钮 @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  await loginAs('admin')
  await page.setViewportSize({ width: 1024, height: 768 })
  await page.goto('/a/crm/objects/opportunity')
  await expect(page.locator('.ant-table-tbody tr.ant-table-row').first()).toBeVisible()
  const actions = page.locator('.ant-table-thead th.zk-col-actions')
  await expect(actions).toBeVisible()
  const shadow = await actions.evaluate((el) => getComputedStyle(el).boxShadow)
  expect(shadow).not.toBe('none')
  // 表头单行：不会因为挤压折成两行
  const tall = await page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('.ant-table-thead th')]
      .filter((el) => el.getBoundingClientRect().height > 64)
      .map((el) => (el.textContent ?? '').trim()),
  )
  expect(tall).toEqual([])
  // 被固定列盖住的表头只可能是横向滚动造成的：此时表格一定可以横向滚动
  const hidden = await page.evaluate(() => {
    const fixed = document.querySelector('.ant-table-thead th.zk-col-actions')?.getBoundingClientRect()
    if (!fixed) return []
    return [...document.querySelectorAll<HTMLElement>('.ant-table-thead th:not(.zk-col-actions)')]
      .filter((el) => el.getBoundingClientRect().right > fixed.left + 1)
      .map((el) => (el.textContent ?? '').trim())
  })
  if (hidden.length > 0) {
    const scrollable = await page.evaluate(() => {
      const el = document.querySelector<HTMLElement>('.ant-table-content, .ant-table-body')
      return !!el && el.scrollWidth > el.clientWidth
    })
    expect(scrollable).toBe(true)
  }
  const header = page.locator('[data-zk="page-header"]')
  await expect(header.locator('.ant-btn-primary:visible')).toHaveCount(1)
  await shot(page, 'after-site-list-1024')
})

test('站点设置：整行可点编辑，不再每行一个 "编辑" 按钮 @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.settings.get', () => ({ settings: { 'site.name': '集团业务平台' } }))
  await loginAs('admin')
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/admin/settings')
  const row = page.locator('.ant-table-tbody tr.ant-table-row').first()
  await expect(row).toBeVisible()
  await expect(page.locator('main').getByRole('button', { name: /^编\s?辑$/ })).toHaveCount(0)
  await shot(page, 'after-admin-settings')
  await row.locator('td').first().click()
  await expect(page.getByRole('dialog')).toBeVisible()
})

test.describe('窄屏工作室 @mock', () => {
  test.use({ viewport: { width: 375, height: 812 } })

  test('375 宽：整页降级为请在电脑上使用，不挂载设计器 @mock', async ({ page, loginAs }) => {
    await loginAs('admin')
    await page.goto('/studio/crm')
    await expect(page.locator('[data-page="studio-desktop-only"]')).toBeVisible()
    await expect(page.locator('[data-zk="studio-header"]')).toHaveCount(0)
    await expect(page.locator('[data-action="studio-desktop-only-home"]')).toBeVisible()
  })

  test('768 宽工作室页头不横向溢出：应用名截断，"发布" 收进 "⋯" @mock', async ({
    page,
    crm: _crm,
    loginAs,
  }) => {
    await page.setViewportSize({ width: 768, height: 812 })
    await loginAs('admin')
    await page.goto('/studio/crm')
    const header = page.locator('[data-zk="studio-header"]')
    await expect(header).toBeVisible()
    await page.waitForLoadState('networkidle')
    const over = await header.evaluate((el) => el.scrollWidth - el.clientWidth)
    expect(over).toBeLessThanOrEqual(1)
    const hb = await header.boundingBox()
    expect(hb && hb.x + hb.width <= 768 + 1).toBe(true)
    await shot(page, 'after-studio-375')
    await page.locator('[data-action="studio-more"]').click()
    await expect(page.locator('[data-action^="overflow-"]').first()).toBeVisible()
  })
})
