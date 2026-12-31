// 控制台外壳收尾（ADR-480）：SPA 内登录后个人偏好的暗色立即生效；对话框关闭而触发按钮已被移除时焦点不落到 <body>。
import { installAdminOps } from '../../mock/adminOps.ts'
import { PASSWORD } from '../../mock/crm.ts'
import { LoginPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('登录后经前端路由进入，个人偏好的暗色不刷新就生效 @mock', async ({ page, backend, crm: _crm }) => {
  backend.on('platform.ui.preferences.get', () => ({
    preferences: { 'assistant.onboarding': 'done', theme: 'dark' },
    defaults: {},
  }))
  const login = new LoginPage(page)
  await login.goto()
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'light')
  await login.login('sales1', PASSWORD)
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
})

test('确认后触发按钮消失：焦点回到原来所在的区块，Shift+Tab 不跳到 "跳到主要内容" @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  installAdminOps(backend)
  await loginAs('sales1')
  await page.goto('/me/security')
  const active = () =>
    page.evaluate(() => {
      const a = document.activeElement
      return a ? `${a.tagName}${a.className.includes('zk-skip-link') ? '.skip' : ''}` : ''
    })
  const btn = page.locator('[data-action="session-revoke-others"]')
  // 取消：焦点回到触发按钮
  await btn.click()
  await expect(page.locator('.ant-modal-confirm')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.locator('.ant-modal-confirm')).toBeHidden()
  await expect(btn).toBeFocused()
  // 确认：按钮随列表刷新消失，焦点不在 <body>
  await btn.click()
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(page.locator('.ant-modal-confirm')).toBeHidden()
  await expect(btn).toHaveCount(0)
  await expect.poll(active).not.toBe('BODY')
  // 焦点在原来所在的 "登录设备" 区块上，Shift+Tab 回到区块之前的页面元素，而不是 "跳到主要内容"
  await expect(page.locator('[data-zk="login-sessions"]')).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  expect(await active()).not.toBe('A.skip')
  expect(await page.evaluate(() => !!document.activeElement?.closest('#main'))).toBe(true)
})

test('AI 首页（整高对话页）默认实底：页面工具条不铺玻璃层，底色与外壳一致，侧栏右侧没有浅色矩形 @mock', async ({
  page,
  loginAs,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/assistant')
  const bar = page.locator('[data-zk="shell-pagebar"]')
  await expect(bar).toBeVisible()
  const look = await bar.evaluate((e) => {
    const cs = getComputedStyle(e)
    const before = getComputedStyle(e, '::before')
    const shell = e.closest('.zk-shell')
    return {
      bg: cs.backgroundColor,
      shellBg: shell ? getComputedStyle(shell).backgroundColor : '',
      border: cs.borderBottomStyle,
      before: before.content,
    }
  })
  expect(look).toEqual({ bg: 'rgb(255, 255, 255)', shellBg: 'rgb(255, 255, 255)', border: 'none', before: 'none' })
})
