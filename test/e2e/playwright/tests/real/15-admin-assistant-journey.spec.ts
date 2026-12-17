// 管理员 AI 助理旅程（真实后端，第 20.6.6 节、ADR-209～214）：侧栏「AI 助理」分组 → 助理设置（就绪清单）→
// 模型与计费 · 计费与用量（只计量横幅、页签）→ 部门用量 → 运行环境（状态卡）→ 技能分发（侧栏高亮正确）→ 375 宽度。
// 第八轮管理后台分组（ADR-421）："启用与概览" 改名 "助理设置"；计费与用量、部门用量并入 "模型与计费" 的页签（/admin/models/*）。
// 截图写到 ZEOKEEL_E2E_SHOTS_DIR（默认测试输出目录）。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { LoginPage } from '../../pages/index.ts'
import { expect, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''

const shot = (page: Page, name: string) =>
  page.screenshot({
    path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`),
    fullPage: true,
  })

function watchErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  return errors
}

test('管理员 AI 助理旅程：就绪清单 → 计费与用量 → 部门用量 → 运行环境 → 技能分发 @real', async ({ page }) => {
  test.setTimeout(120_000)
  const errors = watchErrors(page)
  await new LoginPage(page).goto('/admin/assistant')
  await new LoginPage(page).login(adminUser, adminPass)

  // 助理设置：结论 + 清单（每项有业务说明与去配置）
  await expect(page).toHaveURL(/\/admin\/assistant$/)
  await expect(page.locator('[data-zk="readiness-verdict"]')).toBeVisible()
  await expect(page.locator('[data-zk="readiness-item"]').first()).toBeVisible()
  await expect(page.locator('[data-zk="readiness-item"][data-key="billing"]')).toContainText('只记录用量')
  await expect(page.locator('.ant-menu-item-selected').first()).toContainText('助理设置')
  await expect(page.getByText(/platform\.[a-z]+\./)).toHaveCount(0)
  await shot(page, 'real-01-readiness')

  // 模型与计费 → 计费与用量页签：默认只计量横幅 + 概览页签
  await page.locator('.ant-menu-item').filter({ hasText: '模型与计费' }).click()
  await expect(page).toHaveURL(/\/admin\/models$/)
  await page.getByRole('tab', { name: '计费与用量', exact: true }).click()
  await expect(page).toHaveURL(/\/admin\/models\/billing/)
  await expect(page.locator('.ant-menu-item-selected').first()).toContainText('模型与计费')
  await expect(page.locator('[data-zk="billing-mode"]')).toHaveAttribute('data-mode', 'metering')
  await expect(page.locator('[data-zk="billing-mode"]')).toContainText('当前只记录用量，不拦截')
  await expect(page.locator('[data-zk="billing-kpis"]')).toBeVisible()
  await expect(page.locator('[data-zk="billing-kpi-spent"]')).toHaveText(/^[¥$€£]\d{1,3}(,\d{3})*\.\d{2}$|^—$/)
  await shot(page, 'real-02-billing-overview')
  // 开启前检查对话框：只看不开
  await page.locator('[data-action="billing-enable"]').click()
  await expect(page.getByRole('dialog')).toContainText('开启前检查')
  await shot(page, 'real-03-billing-enable-check')
  await page.keyboard.press('Escape')

  await page.getByRole('tab', { name: '用量', exact: true }).click()
  await expect(page).toHaveURL(/tab=usage/)
  await expect(page.locator('[data-zk="billing-usage-filters"]')).toBeVisible()
  await shot(page, 'real-04-billing-usage')
  await page.getByRole('tab', { name: '预算与账户', exact: true }).click()
  await expect(page).toHaveURL(/tab=budgets/)
  await shot(page, 'real-05-billing-budgets')

  // 部门用量：同一入口的页签
  await page.getByRole('tab', { name: '部门用量', exact: true }).click()
  await expect(page).toHaveURL(/\/admin\/models\/usage$/)
  await expect(page.locator('[data-zk="dept-usage-page"]')).toBeVisible()
  await shot(page, 'real-06-dept-usage')

  // 运行环境：状态卡（可用 / 未开启 / 不支持），技术词不在主视图
  await page.locator('.ant-menu-item').filter({ hasText: '运行环境' }).click()
  await expect(page).toHaveURL(/\/admin\/runtime$/)
  await expect(page.locator('[data-zk="runtime-status"]')).toBeVisible()
  await expect(page.locator('.ant-menu-item-selected').first()).toContainText('运行环境')
  await shot(page, 'real-07-runtime')

  // 技能分发：侧栏高亮 技能分发本身（不是分组名或别的项）
  await page.goto('/admin/skills')
  await expect(page.locator('.ant-menu-item-selected')).toHaveCount(1)
  await expect(page.locator('.ant-menu-item-selected')).toContainText('技能分发')
  await shot(page, 'real-08-skills-nav')

  // 375：计费概览不横向滚动
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto('/admin/models/billing')
  await expect(page.locator('[data-zk="billing-kpis"]')).toBeVisible()
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'real-09-billing-375')
  await page.goto('/admin/assistant')
  await expect(page.locator('[data-zk="readiness-verdict"]')).toBeVisible()
  await shot(page, 'real-10-readiness-375')

  expect(errors).toEqual([])
})
