// 第八轮 r8glass（ADR-435～439）+ v3 默认实底 / 沉浸外观开关（ADR-553）：默认实底、可选液态玻璃、
// 内置矢量背景、自定义背景、减少透明度、全站默认；
// 自查截图（ZEOKEEL_R8GLASS_SHOTS=1 时生成全部宽度 × 明暗 × 背景的组合）。
import type { Page } from '@playwright/test'
import type { MockBackend } from '../../mock/backend.ts'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR ?? 'test-results/r8glass'
const ALL_SHOTS = process.env.ZEOKEEL_R8GLASS_SHOTS === '1'
const BUILTINS = ['aurora', 'ridge', 'ripple', 'mist', 'prism', 'paper'] as const

// 1×1 PNG（上传流程：浏览器转 JPEG 后交给服务端）
const PNG_1PX = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==',
  'base64',
)

/** 一张明暗对比强烈的 "照片"（检验自定义背景下的文字对比度）。 */
const PHOTO = `data:image/svg+xml;base64,${Buffer.from(
  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1600 1000"><defs><linearGradient id="s" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#1B3A6B"/><stop offset=".55" stop-color="#F29E4C"/><stop offset="1" stop-color="#FCE9C8"/></linearGradient></defs><rect width="1600" height="1000" fill="url(#s)"/><circle cx="1100" cy="520" r="90" fill="#FFF4D6"/><path d="M0 700 L260 480 L460 640 L700 400 L980 660 L1220 500 L1600 720 V1000 H0Z" fill="#14202E"/><path d="M0 860 L300 760 L640 840 L1000 740 L1600 880 V1000 H0Z" fill="#0A1018"/></svg>`,
).toString('base64')}`

async function shot(page: Page, name: string) {
  await animationsSettled(page)
  await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

/** 用固定的偏好与全站默认覆盖 preferences.get。 */
function usePrefs(backend: MockBackend, preferences: Record<string, unknown>, site?: Record<string, unknown>) {
  backend.on('platform.ui.preferences.get', () => ({
    preferences: { 'assistant.onboarding': 'done', ...preferences },
    defaults: site ? { appearance: site } : {},
  }))
}

/** 侧栏底色的不透明度（rgba 的 alpha；不透明为 1）。 */
async function siderAlpha(page: Page, selector = '[data-zk="app-sider"]'): Promise<number> {
  return page.locator(selector).first().evaluate((el) => {
    // rgba(r, g, b, a) 或 color(srgb r g b / a)（color-mix 的结果）
    const bg = getComputedStyle(el).backgroundColor
    const slash = bg.match(/\/\s*([\d.]+)\s*\)$/)
    if (slash) return Number(slash[1])
    const m = bg.match(/rgba\([^,]+,[^,]+,[^,]+,\s*([\d.]+)\)/)
    return m ? Number(m[1]) : 1
  })
}

test('AI 首页敞开：背景直接透出来，待办与下一步是玻璃卡片；对话正文在玻璃卡片里；管理后台仍是接近实底的内容层 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  usePrefs(backend, { theme: 'dark', appearance: { background: 'builtin:ridge' } })
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="backdrop"]')).toBeAttached()
  // 深色远山：页面色叠 0%，背景完整可见
  expect(await siderAlpha(page, '.zk-shell-col')).toBeLessThan(0.2)
  expect(await siderAlpha(page, '.zk-home-step')).toBeGreaterThan(0.5)
  await page.locator('[data-zk="assistant-input"]').fill('帮我汇总本周的待办')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toBeVisible({ timeout: 15_000 })
  expect(await siderAlpha(page, '.zk-ai-thread')).toBeGreaterThan(0.5)
  await page.goto('/admin/users')
  await expect(page.locator('[data-zk="backdrop"]')).toBeAttached()
  expect(await siderAlpha(page, '.zk-shell-col')).toBeGreaterThan(0.5)
})

test('认证页（登录）是固定品牌场景：默认保持液态玻璃 @mock', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/login')
  await expect(page.locator('.zk-auth-card')).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'on')
})

test('默认实底；开启沉浸外观后外壳变为玻璃侧栏 + 内容层、可选内置背景；减少透明度后为实底；刷新后保持 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/appearance')
  await expect(page.locator('[data-page="me-appearance"]')).toBeVisible()
  // 默认实底：不开启玻璃、不铺环境光、没有背景层；背景选择在开启沉浸外观后才出现
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'off')
  await expect(page.locator('[data-zk="backdrop"]')).toHaveCount(0)
  await expect(page.locator('[data-action="appearance-bg-ridge"]')).toHaveCount(0)
  expect(await page.evaluate(() => getComputedStyle(document.body, '::before').backgroundImage)).toBe('none')
  // 开启沉浸外观：纯色也有玻璃与环境光，仍没有背景图
  await page.locator('[data-zk="appearance-immersive"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'on')
  await expect(page.locator('[data-zk="backdrop"]')).toHaveCount(0)
  await page.locator('[data-action="appearance-bg-ridge"]').click()
  await expect(page.locator('[data-action="appearance-bg-ridge"]')).toHaveAttribute('aria-checked', 'true')
  await expect(page.locator('html')).toHaveAttribute('data-zk-bg', 'image')
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'on')
  await expect(page.locator('[data-zk="backdrop"]')).toHaveAttribute('data-bg', 'builtin:ridge')
  // 背景是独立的静态 SVG（不内联进入口包）
  const img = await page
    .locator('.zk-backdrop-img')
    .evaluate((el) => getComputedStyle(el).backgroundImage)
  expect(img).toContain('/backgrounds/ridge-light.svg')
  expect(await siderAlpha(page)).toBeLessThan(1)
  // 本地缓存（避免首屏闪烁）
  const cache = await page.evaluate(() => localStorage.getItem('zeokeel.appearance'))
  expect(cache).toContain('builtin:ridge')

  // 减少透明度：侧栏变实底，背景仍在
  await page.locator('[data-zk="appearance-reduce"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'off')
  await expect.poll(() => siderAlpha(page)).toBe(1)
  await page.locator('[data-zk="appearance-reduce"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'on')

  // 刷新后仍是远山（服务端偏好 + 缓存）
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="backdrop"]')).toHaveAttribute('data-bg', 'builtin:ridge')
  // 下拉菜单是玻璃（半透明 + 模糊）：玻璃面画在 ::before 上（ADR-478，外投影留在宿主上）
  await page.locator('[data-action="user-menu"]').click()
  const menu = page.locator('.ant-dropdown-menu').first()
  await expect(menu).toBeVisible()
  await expect
    .poll(() => menu.evaluate((el) => getComputedStyle(el, '::before').backdropFilter))
    .toContain('blur')
})

test('自定义背景：上传 → 选中 "我的图片"，出现模糊与淡化；移除后回到纯色 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/appearance')
  await page.locator('[data-zk="appearance-immersive"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-glass', 'on')
  await page.locator('[data-zk="appearance-file-me"]').setInputFiles({
    name: 'bg.png',
    mimeType: 'image/png',
    buffer: PNG_1PX,
  })
  await expect(page.locator('[data-action="appearance-bg-custom"]')).toHaveAttribute('aria-checked', 'true')
  const set = backend.calls.find((c) => c.capability === 'platform.ui.background.set')
  expect(String(set?.args.dataUri)).toMatch(/^data:image\/jpeg;base64,/)
  await expect(page.locator('[data-zk="appearance-blur"]')).toBeVisible()
  await expect(page.locator('[data-zk="appearance-dim"]')).toBeVisible()
  await expect(page.locator('[data-zk="backdrop"]')).toHaveAttribute('data-bg', 'custom')
  await page.locator('[data-action="appearance-remove"]').click()
  await expect(page.locator('[data-action="appearance-bg-plain"]')).toHaveAttribute('aria-checked', 'true')
  await expect(page.locator('[data-zk="backdrop"]')).toHaveCount(0)
})

test('管理员设置全站默认背景；成员没选过背景时看到它 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/me/appearance')
  const site = page.locator('[data-zk="appearance-site"]')
  await expect(site).toBeVisible()
  await site.locator('[data-action="appearance-site-mist"]').click()
  await site.locator('[data-action="appearance-site-apply"]').click()
  await expect.poll(() => backend.calls.some((c) => c.capability === 'platform.ui.appearance.default.set')).toBe(true)
  // 本人没选过背景：全站默认生效，选项卡片上标注 "全站默认"
  await page.reload()
  await expect(page.locator('[data-zk="backdrop"]')).toHaveAttribute('data-bg', 'builtin:mist')
  await expect(page.locator('[data-action="appearance-bg-mist"]')).toContainText('全站默认')
})

test('员工没有全站默认设置；个人菜单 "外观" 里有 "外观设置" 入口 @mock', async ({ page, crm: _crm, loginAs }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-action="user-menu"]').click()
  await page.getByRole('menuitem', { name: '外观' }).hover()
  await page.locator('[data-zk="user-menu-appearance-more"]').click()
  await expect(page).toHaveURL(/\/me\/appearance$/)
  await expect(page.locator('[data-zk="appearance-site"]')).toHaveCount(0)
})

test.describe('自查截图 @mock', () => {
  test.skip(!ALL_SHOTS, '只在 ZEOKEEL_R8GLASS_SHOTS=1 时生成')
  test.setTimeout(600_000)
  for (const width of [1440, 820, 375]) {
    for (const scheme of ['light', 'dark'] as const) {
      test(`${width} ${scheme}：纯色、6 张内置背景、自定义、减少透明度 @mock`, async ({
        page,
        context,
        backend,
        crm: _crm,
        loginAs,
      }) => {
        await installAssistant(backend, context)
        await page.setViewportSize({ width, height: width === 375 ? 812 : 900 })
        await loginAs('admin')
        backend.on('platform.ui.background.get', () => ({
          dataUri: PHOTO,
          version: 'abcdef0123456789',
          width: 1600,
          height: 1000,
          stats: { min: 0.01, max: 0.86, mean: 0.3 },
        }))
        const states: [string, Record<string, unknown>][] = [
          ['plain', { background: 'plain' }],
          ...BUILTINS.map((b) => [b, { background: `builtin:${b}` }] as [string, Record<string, unknown>]),
          ['custom', { background: 'custom', customVersion: 'abcdef0123456789', blur: 24, dim: 20 }],
          ['custom-sharp', { background: 'custom', customVersion: 'abcdef0123456789', blur: 0, dim: 0 }],
          ['ridge-reduce', { background: 'builtin:ridge', reduceTransparency: true }],
        ]
        for (const [name, appearance] of states) {
          usePrefs(backend, { theme: scheme, appearance })
          await page.goto('/assistant')
          await expect(page.locator('[data-zk="ai-shell"]')).toBeVisible()
          if (name !== 'plain') await expect(page.locator('[data-zk="backdrop"]')).toBeAttached()
          await page.waitForTimeout(300)
          await shot(page, `${width}-${scheme}-${name}`)
        }
        // 对话页（正文在玻璃卡片里）
        if (width !== 820) {
          usePrefs(backend, { theme: scheme, appearance: { background: 'builtin:ridge' } })
          await page.goto('/assistant')
          await page.locator('[data-zk="assistant-input"]').fill('帮我汇总本周的待办')
          await page.locator('[data-action="assistant-send"]').click()
          await expect(page.locator('[data-zk="chat-entries"]')).toBeVisible({ timeout: 15_000 })
          await page.waitForTimeout(1500)
          await shot(page, `${width}-${scheme}-chat-ridge`)
        }
        // 管理后台（表格页）与外观设置页
        usePrefs(backend, { theme: scheme, appearance: { background: 'builtin:aurora' } })
        await page.goto('/admin/users')
        await expect(page.locator('.ant-spin-spinning')).toHaveCount(0)
        await page.waitForTimeout(600)
        await shot(page, `${width}-${scheme}-admin-aurora`)
        await page.goto('/me/appearance')
        await expect(page.locator('[data-page="me-appearance"]')).toBeVisible()
        await page.waitForTimeout(400)
        await shot(page, `${width}-${scheme}-settings`)
        if (width === 1440) {
          await page.goto('/assistant')
          await page.locator('[data-action="user-menu"]').click()
          await page.getByRole('menuitem', { name: '外观' }).hover()
          await page.waitForTimeout(400)
          await shot(page, `${width}-${scheme}-menu-aurora`)
        }
      })
    }
  }
  for (const scheme of ['light', 'dark'] as const) {
    test(`手机 375 ${scheme}：背景、玻璃顶栏与标签栏、减少透明度 @mock`, async ({
      page,
      context,
      backend,
      crm: _crm,
      loginAs,
    }) => {
      await installAssistant(backend, context)
      await page.setViewportSize({ width: 375, height: 760 })
      await loginAs('sales1')
      for (const [name, appearance] of [
        ['plain', { background: 'plain' }],
        ['aurora', { background: 'builtin:aurora' }],
        ['ridge', { background: 'builtin:ridge' }],
        ['paper', { background: 'builtin:paper' }],
        ['ridge-reduce', { background: 'builtin:ridge', reduceTransparency: true }],
      ] as const) {
        usePrefs(backend, { theme: scheme, appearance })
        await page.goto('/m/me')
        await expect(page.locator('[data-zk="me-more"]')).toBeVisible()
        await page.waitForTimeout(400)
        await shot(page, `m375-${scheme}-${name}-me`)
        await page.goto('/m/assistant')
        await page.waitForTimeout(400)
        await shot(page, `m375-${scheme}-${name}-assistant`)
      }
    })
  }
})
