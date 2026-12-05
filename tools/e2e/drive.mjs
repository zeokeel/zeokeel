// 开发期工具：用无头 Chromium 打开宿主的登录地址，等界面稳定后截图，并输出控制台错误与页面异常。
// 配合 tools/dshrecord 使用，可录制 DSH 参考宿主或 ZeoKeel 的完整流量。
//
//   PLAYWRIGHT=<playwright 包目录> node tools/e2e/drive.mjs <url> <截图.png> [等待秒数=8]
//
// 输出：每行一个 JSON（console / pageerror / requestfailed / done）。
import { createRequire } from 'node:module'

const [url, shot, waitSeconds = '8'] = process.argv.slice(2)
if (!url || !shot) {
  console.error('usage: node tools/e2e/drive.mjs <url> <screenshot.png> [seconds]')
  process.exit(2)
}
const require = createRequire(import.meta.url)
const { chromium } = require(process.env.PLAYWRIGHT ?? 'playwright')

const log = (kind, data) => console.log(JSON.stringify({ kind, ...data }))
const browser = await chromium.launch()
const page = await browser.newPage({ viewport: { width: 1280, height: 800 } })
page.on('console', msg => {
  if (msg.type() === 'error' || msg.type() === 'warning') log('console', { type: msg.type(), text: msg.text() })
})
page.on('pageerror', err => log('pageerror', { text: String(err) }))
page.on('requestfailed', req => log('requestfailed', { url: req.url(), error: req.failure()?.errorText }))
await page.goto(url, { waitUntil: 'domcontentloaded' })
await page.waitForTimeout(Number(waitSeconds) * 1000)
await page.screenshot({ path: shot })
const text = (await page.locator('body').innerText()).slice(0, 400)
log('done', { title: await page.title(), url: page.url(), text })
await browser.close()
