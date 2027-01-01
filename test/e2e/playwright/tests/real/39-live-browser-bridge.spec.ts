// 真实浏览器插件 + 真实平台桥接的端到端 GUI 覆盖（本地/手动）：
// 在真实 Chromium 中加载解压扩展 → 员工在“我的浏览器”页生成连接码 → 插件弹窗人工点“连接”完成 WSS 配对 →
// 真实模型通过个人助理调用 browser_open/browser_read 打开本地测试页并读取标题。
// 需要本地部署使用 https://（server.public_url 必须为 https，插件桥只接受 wss://）与 ZEOKEEL_E2E_BROWSER_BRIDGE=1；
// 启动时在 Xvfb 下运行（headless: false，扩展只在有界面模式加载）。
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from '@playwright/test'
import { LoginPage } from '../../pages/index.ts'
import { liveEnabled, liveUser, loginViaUI, newConversation, sendMessage, waitTask } from '../../support/live.ts'
import { expect, realTest as test } from '../../support/real.ts'

const bridgeEnabled = process.env.ZEOKEEL_E2E_BROWSER_BRIDGE === '1'
const extensionDir = fileURLToPath(new URL('../../../../../browser-extension/', import.meta.url))

test.describe.serial('真实 Chromium 插件 + 平台浏览器桥接', () => {
  let site: Server
  let siteURL = ''

  test.beforeAll(async () => {
    test.skip(!bridgeEnabled || !liveEnabled, '需要 ZEOKEEL_E2E_BROWSER_BRIDGE=1 与真实模型部署（https）')
    site = createServer((req, res) => {
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' })
      res.end('<!doctype html><html><head><meta charset="utf-8"><title>客户登记</title></head><body><h1>客户登记</h1><p>这是浏览器桥接测试页</p></body></html>')
    })
    await new Promise<void>((resolve) => site.listen(0, '127.0.0.1', resolve))
    const addr = site.address()
    siteURL = `http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}/`
  })
  test.afterAll(async () => {
    if (site) await new Promise<void>((resolve) => site.close(() => resolve()))
  })

  test('扩展加载 → /me/browser 连接 → 弹窗确认 → 助理打开页面读取标题 @real', async ({ baseURL }) => {
    test.skip(!bridgeEnabled || !liveEnabled, '需要 ZEOKEEL_E2E_BROWSER_BRIDGE=1 与真实模型部署')
    const alice = liveUser('alice')
    test.skip(!alice || !baseURL || !baseURL.startsWith('https://'), '需要 alice 账号与 https 部署地址')
    if (!alice || !baseURL) return
    test.setTimeout(900_000)

    const profile = mkdtempSync(join(tmpdir(), 'zk-browser-ext-'))
    const extCtx = await chromium.launchPersistentContext(profile, {
      headless: false,
      baseURL,
      ignoreHTTPSErrors: true,
      locale: 'zh-CN',
      viewport: { width: 1440, height: 900 },
      args: [`--disable-extensions-except=${extensionDir}`, `--load-extension=${extensionDir}`, '--no-sandbox', '--ignore-certificate-errors'],
    })
    try {
      let sw = extCtx.serviceWorkers()[0]
      if (!sw) sw = await extCtx.waitForEvent('serviceworker', { timeout: 30_000 })
      const extId = new URL(sw.url()).host

      const browserPage = await extCtx.newPage()
      await new LoginPage(browserPage).goto('/me/browser')
      await new LoginPage(browserPage).login(alice.username, alice.password)
      const card = browserPage.locator('[data-zk="browser-connection"]')
      await expect(card).toBeVisible({ timeout: 30_000 })
      await card.getByRole('button', { name: '连接这台浏览器' }).click()
      await expect(card.locator('[data-zk="browser-pair-code"]')).toContainText(/-/, { timeout: 30_000 })
      await expect.poll(() => browserPage.evaluate(() => window.location.hash), { timeout: 30_000 }).toContain('zk-pair=')

      // 插件弹窗识别连接码后需要员工人工确认（真实扩展 GUI）。
      const popup = await extCtx.newPage()
      let confirmVisible = false
      for (let i = 0; i < 20 && !confirmVisible; i++) {
        await popup.goto(`chrome-extension://${extId}/src/popup.html`)
        confirmVisible = await popup.locator('#viewConfirm').isVisible().catch(() => false)
        if (!confirmVisible) await popup.waitForTimeout(800)
      }
      expect(confirmVisible, '插件弹窗应显示待确认连接').toBe(true)
      await expect(popup.locator('#confirmHost')).toContainText(new URL(baseURL).hostname)
      await popup.locator('#confirmPair').click()
      await expect(popup.locator('#viewPaired')).toBeVisible({ timeout: 30_000 })
      await expect(popup.locator('#statusChipText')).toHaveText('已连接', { timeout: 30_000 })

      // 平台“我的浏览器”页看到已连接设备。
      await expect(card.locator('[data-zk="browser-device"]')).toContainText('已连接', { timeout: 60_000 })

      // 另一个普通浏览器上下文（员工）让真实模型经平台调用扩展打开本地测试页并读取标题。
      const asstBrowser = await chromium.launch({ headless: true, args: ['--no-sandbox', '--ignore-certificate-errors'] })
      const asstCtx = await asstBrowser.newContext({ baseURL, ignoreHTTPSErrors: true, locale: 'zh-CN', viewport: { width: 1440, height: 900 } })
      try {
        const asst = await asstCtx.newPage()
        await loginViaUI(asst, alice, '/assistant')
        await newConversation(asst)
        await sendMessage(asst, `请用浏览器工具打开 ${siteURL} 并读取页面标题，只回答标题，不要提问。`)
        const reply = await waitTask(asst, '客户登记')
        expect(reply, `回复应包含页面标题：${reply}`).toContain('客户登记')
      } finally {
        await asstCtx.close()
        await asstBrowser.close()
      }
    } finally {
      await extCtx.close()
      rmSync(profile, { recursive: true, force: true })
    }
  })
})
