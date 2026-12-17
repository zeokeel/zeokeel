// 可安装应用（第 12.14 节，ADR-433、434）：manifest 可被浏览器识别；个人菜单里的 "安装到桌面" 只在浏览器支持时出现，
// 点击调起浏览器的安装对话框；iPhone / iPad 给出 "分享 → 添加到主屏幕" 的步骤。
import { expect, mockTest as test } from '../../support/fixtures.ts'

const IPAD =
  'Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1'

test('manifest 被 Chromium 识别，没有解析错误 @mock', async ({ page }) => {
  await page.goto('/login')
  const cdp = await page.context().newCDPSession(page)
  const m = await cdp.send('Page.getAppManifest')
  expect(m.url).toMatch(/\/manifest\.webmanifest$/)
  expect(m.errors).toEqual([])
})

test('个人菜单：浏览器发出安装事件后出现 "安装到桌面"，点击调起浏览器对话框 @mock', async ({ page, loginAs }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/apps')
  const menu = page.locator('.ant-dropdown:visible [role="menu"]').first()
  await page.locator('[data-action="user-menu"]').click()
  await expect(menu.getByRole('menuitem', { name: /外观/ })).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: '安装到桌面' })).toHaveCount(0)
  await page.keyboard.press('Escape')
  // 模拟 Chromium 的 beforeinstallprompt
  await page.evaluate(() => {
    const e = new Event('beforeinstallprompt', { cancelable: true }) as Event & Record<string, unknown>
    e.prompt = async () => {
      ;(window as unknown as { __prompted: boolean }).__prompted = true
    }
    e.userChoice = Promise.resolve({ outcome: 'accepted' })
    window.dispatchEvent(e)
  })
  await page.locator('[data-action="user-menu"]').click()
  await menu.getByRole('menuitem', { name: '安装到桌面' }).click()
  await expect.poll(() => page.evaluate(() => (window as unknown as { __prompted?: boolean }).__prompted)).toBe(true)
  // 用过一次后入口消失（浏览器会在可以再次安装时重新发事件）
  await page.locator('[data-action="user-menu"]').click()
  await expect(menu.getByRole('menuitem', { name: /外观/ })).toBeVisible()
  await expect(menu.getByRole('menuitem', { name: '安装到桌面' })).toHaveCount(0)
})

test.describe('iPad Safari', () => {
  test.use({ userAgent: IPAD, viewport: { width: 1180, height: 820 } })
  test('个人菜单 "添加到主屏幕" 打开分享步骤 @mock', async ({ page, loginAs }) => {
    await loginAs('admin')
    await page.goto('/apps')
    // 手工步骤的判断在页面加载完 3 秒后按需加载
    await page.waitForTimeout(3500)
    await page.locator('[data-action="user-menu"]').click()
    await page.locator('.ant-dropdown:visible').getByRole('menuitem', { name: '添加到主屏幕' }).click()
    const dialog = page.getByRole('dialog', { name: '添加到主屏幕' })
    await expect(dialog).toBeVisible()
    await expect(dialog.locator('li')).toHaveCount(3)
    await expect(dialog.locator('[data-zk="ios-share-icon"]')).toBeVisible()
    await page.screenshot({ path: test.info().outputPath('ipad-guide.png') })
  })
})
