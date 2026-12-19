// 企业机器人的网页嵌入与微信服务号渠道（第 23.6.3.2 节，ADR-409～412）：
// 管理员：网页渠道未启用时提示启用后生成 → 启用保存后出现访问链接与嵌入代码、预览弹窗、重置访问密钥（确认后旧链接失效）；
//   服务号：始终提示需要公网可访问的地址，没有对外地址时"未连通"并说明原因，有公网地址时"等待微信验证"，给出服务器地址与填写说明；
//   手机宽度与深色模式不横向溢出。
import type { Page } from '@playwright/test'
import { installBots } from '../../mock/bots.ts'
import { installKB, sampleKB } from '../../mock/kb.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/bot-embed-${name}.png`, fullPage })
}

test('管理员：网页嵌入的链接、嵌入代码、预览与重置；服务号的公网提示与连通状态 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const sample = sampleKB([crm.users.manager.id], [])
  const kb = installKB(backend, { kbs: [sample] })
  const bots = installBots(backend, kb, context)
  bots.mpConfigured = true
  const at = new Date().toISOString()
  bots.bots.push({
    id: '0193aaaa-0000-7000-8000-000000000002',
    name: '客服小助手',
    avatar: '',
    intro: '',
    greeting: '你好，有什么可以帮你？',
    persona: '',
    modelKey: '',
    fallbackText: '没查到',
    audience: 'external',
    enabled: true,
    kbIds: [sample.id],
    channels: [],
    createdAt: at,
    updatedAt: at,
  })
  // 预览里的嵌入页由平台后端提供；这里给一个占位页
  await context.route(/\/bot\/web\/[A-Za-z0-9_-]+$/, (route) =>
    route.fulfill({
      contentType: 'text/html; charset=utf-8',
      body: '<!doctype html><title>嵌入页</title><p data-embed>嵌入聊天页</p>',
    }),
  )
  await page.setViewportSize({ width: 1280, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/integrations/bots/0193aaaa-0000-7000-8000-000000000002')

  // 1) 网页渠道：还没启用时提示启用后生成
  const web = page.locator('[data-zk="bot-channel"][data-kind="web"]')
  await expect(web.locator('[data-zk="bot-embed"]')).toHaveAttribute('data-state', 'nokey', { timeout: 15_000 })
  await expect(web).toContainText('启用并保存后')

  // 2) 服务号：没有对外地址 → 未连通并说明原因；始终提示需要公网
  const mp = page.locator('[data-zk="bot-channel"][data-kind="mp"]')
  await expect(mp).toContainText('需要公网可访问的地址')
  await mp.locator('[data-action="bot-channel-toggle"]').click()
  await mp.locator('[data-field="token"]').fill('zeokeelToken01')
  await mp.locator('[data-action="bot-channel-save"]').click()
  await expect(mp.locator('[data-zk="bot-mp"]')).toHaveAttribute('data-state', 'unreachable')
  await expect(mp.locator('[data-zk="bot-mp-reason"]')).toContainText('还没有设置对外访问地址')
  await expect(mp).toContainText('IP 白名单')
  await expect(mp).toContainText('EncodingAESKey')
  await shot(page, '01-mp-unreachable')

  // 3) 启用网页渠道：出现访问链接与嵌入代码（没有对外地址时用当前站点补全）
  await web.locator('[data-action="bot-channel-toggle"]').click()
  await web.locator('[data-action="bot-channel-save"]').click()
  await expect(web.locator('[data-zk="bot-embed"]')).toHaveAttribute('data-state', 'ready')
  const key1 = bots.embedKeys['0193aaaa-0000-7000-8000-000000000002'] ?? ''
  expect(key1).toHaveLength(32)
  const origin = new URL(page.url()).origin
  await expect(web.locator('[data-zk="bot-embed-link"]')).toHaveValue(`${origin}/bot/web/${key1}`)
  await expect(web.locator('[data-zk="bot-embed-code"]')).toHaveValue(
    new RegExp(`^<iframe src="${origin}/bot/web/${key1}" title="客服小助手"`),
  )
  await expect(web).toContainText('不需要登录')
  await shot(page, '02-web-ready')

  // 4) 预览：弹窗内嵌入页
  await web.locator('[data-action="bot-embed-preview"]').click()
  const frame = page.frameLocator('.ant-modal iframe')
  await expect(frame.locator('[data-embed]')).toHaveText('嵌入聊天页')
  await shot(page, '03-preview')
  await page.keyboard.press('Escape')

  // 5) 重置访问密钥：确认后链接更新
  await web.locator('[data-action="bot-embed-reset"]').click()
  await expect(page.getByText('旧链接和已经放到网站上的嵌入代码会立即失效')).toBeVisible()
  await page
    .locator('.ant-modal-confirm')
    .getByRole('button', { name: /重\s*置/ })
    .click()
  await expect(page.getByText('已生成新的访问链接')).toBeVisible()
  const key2 = bots.embedKeys['0193aaaa-0000-7000-8000-000000000002'] ?? ''
  expect(key2).not.toBe(key1)
  await expect(web.locator('[data-zk="bot-embed-link"]')).toHaveValue(`${origin}/bot/web/${key2}`)

  // 6) 有公网地址：服务号等待微信验证，服务器地址可复制
  bots.publicUrl = 'https://ai.example.com'
  await page.reload()
  await expect(mp.locator('[data-zk="bot-mp"]')).toHaveAttribute('data-state', 'waiting', { timeout: 15_000 })
  await expect(mp.locator('[data-zk="bot-mp-url"]')).toHaveValue(
    'https://ai.example.com/bot/mp/0193aaaa-0000-7000-8000-000000000002',
  )
  await expect(mp).toContainText('等待微信验证')
  await expect(web.locator('[data-zk="bot-embed-link"]')).toHaveValue(`https://ai.example.com/bot/web/${key2}`)
  await shot(page, '04-mp-waiting', true)

  // 7) 手机宽度 + 深色模式
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await expect(web.locator('[data-zk="bot-embed"]')).toHaveAttribute('data-state', 'ready', { timeout: 15_000 })
  await expect(mp.locator('[data-zk="bot-mp"]')).toBeVisible()
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, '05-narrow-dark', true)
})
