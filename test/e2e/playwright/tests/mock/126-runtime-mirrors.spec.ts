// 运行环境 → 软件源（第 20.9.1 节，ADR-418）：管理员看到员工沙箱当前使用的 npm / PyPI 源（默认国内源），
// 可改为企业私有源（非法地址有提示、不能保存）、恢复默认；手机宽度 + 深色模式可用；读取失败显示原因与重试。
import type { Page } from '@playwright/test'
import { ApiFailure } from '../../mock/backend.ts'
import { installRuntimeAdmin } from '../../mock/runtimeAdmin.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: true })
}

const NPM = 'runtime.mirror.npm_registry'
const PYPI = 'runtime.mirror.pypi_index'

test('管理员：软件源默认国内源 → 改为私有源保存 → 恢复默认 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend)
  const saved: Record<string, unknown> = {}
  const updates: Record<string, unknown>[] = []
  backend.on('platform.settings.get', () => ({ settings: { ...saved } }))
  backend.on('platform.settings.update', (a) => {
    const values = (a.values as Record<string, unknown>) ?? {}
    updates.push(values)
    Object.assign(saved, values)
    return { updated: Object.keys(values) }
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/runtime')
  await page.getByRole('tab', { name: '软件源' }).click()
  const card = page.locator('[data-zk="runtime-mirrors-card"]')
  await expect(card).toBeVisible()
  await expect(card.locator('[data-field="npm"]')).toContainText('https://registry.npmmirror.com')
  await expect(card.locator('[data-field="pypi"]')).toContainText('https://mirrors.aliyun.com/pypi/simple/')
  await expect(card.locator('[data-field="npm"]')).toContainText('默认国内源')
  await expect(card).not.toContainText('NPM_CONFIG_REGISTRY')
  await expect(card.locator('[data-action="runtime-mirrors-save"]')).toBeDisabled()
  await shot(page, 'mirrors-01-default')

  // 非法地址：提示 + 不能保存
  const npmInput = card.locator(`input[data-setting="${NPM}"]`)
  await npmInput.fill('nexus.corp.local/npm')
  await expect(card.locator('[data-field="npm"]')).toContainText('请填写 http:// 或 https:// 开头的完整地址')
  await expect(card.locator('[data-action="runtime-mirrors-save"]')).toBeDisabled()
  await shot(page, 'mirrors-02-invalid')

  // 私有源：保存后显示"已自定义"
  await npmInput.fill('https://nexus.corp.local/repository/npm/')
  await card.locator('[data-action="runtime-mirrors-save"]').click()
  await expect(page.locator('.ant-message')).toContainText('已保存')
  expect(updates.at(-1)).toEqual({
    [NPM]: 'https://nexus.corp.local/repository/npm/',
    [PYPI]: 'https://mirrors.aliyun.com/pypi/simple/',
  })
  await expect(card.locator('[data-field="npm"]')).toContainText('已自定义')
  await expect(card.locator('[data-field="pypi"]')).toContainText('默认国内源')
  await shot(page, 'mirrors-03-custom')

  // 恢复默认
  await card.locator('[data-action="runtime-mirrors-reset"]').click()
  await expect(npmInput).toHaveValue('https://registry.npmmirror.com')
  await card.locator('[data-action="runtime-mirrors-save"]').click()
  await expect(card.locator('[data-field="npm"]')).toContainText('默认国内源')
  expect(updates.at(-1)?.[NPM]).toBe('https://registry.npmmirror.com')
})

test('管理员：手机宽度 + 深色模式下软件源可读、不横向溢出 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  backend.on('platform.settings.get', () => ({
    settings: { [PYPI]: 'https://artifactory.corp.example.com/artifactory/api/pypi/pypi-remote/simple/' },
  }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('admin')
  await page.goto('/admin/runtime')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await page.getByRole('tab', { name: '软件源' }).click()
  const card = page.locator('[data-zk="runtime-mirrors-card"]')
  await expect(card.locator('[data-field="pypi"]')).toContainText('已自定义')
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'mirrors-04-mobile-dark')
})

test('管理员：读取软件源失败时显示原因与重试 @mock', async ({ page, backend, loginAs }) => {
  installRuntimeAdmin(backend)
  backend.on('platform.settings.get', () => {
    throw new ApiFailure(503, 'unavailable', '数据库暂时不可用')
  })
  await loginAs('admin')
  await page.goto('/admin/runtime')
  await page.getByRole('tab', { name: '软件源' }).click()
  const card = page.locator('[data-zk="runtime-mirrors-card"]')
  await expect(card.getByRole('button', { name: /重试/ })).toBeVisible()
  await shot(page, 'mirrors-05-error')
})
