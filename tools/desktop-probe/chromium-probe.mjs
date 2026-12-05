// Chromium 对照组：把同一个壳文档源交给 Chromium，打印控制台错误与首屏规模。
// 用来回答「是不是 WebKit 特有」——两边报同样的解析错误，就不是引擎问题。
//
//   PLAYWRIGHT_BROWSERS_PATH=<dir> node tools/desktop-probe/chromium-probe.mjs <url> [out.png]
//
// 需要 playwright（本机在 /root/.cache/zeokeel-scratch/pw）。
import { chromium } from 'playwright';

const url = process.argv[2];
const shot = process.argv[3];
const browser = await chromium.launch({ args: ['--no-sandbox'] });
const page = await browser.newPage({ viewport: { width: 1280, height: 820 } });
const errors = [];
const failed = [];
page.on('console', (m) => {
  if (m.type() === 'error') errors.push(`[console:error] ${m.text()}`);
});
page.on('pageerror', (e) => errors.push(`[pageerror] ${e.message}`));
page.on('requestfailed', (r) => failed.push(`${r.url()} :: ${r.failure()?.errorText}`));
await page.goto(url, { waitUntil: 'load', timeout: 60000 }).catch((e) => errors.push(`[goto] ${e.message}`));
await page.waitForTimeout(12000);
const summary = await page.evaluate(() => ({
  title: document.title,
  elements: document.querySelectorAll('*').length,
  bigBoxes: [...document.querySelectorAll('body *')].filter((el) => {
    const r = el.getBoundingClientRect();
    return r.width > 40 && r.height > 20;
  }).length,
  bodyText: document.body.textContent.replace(/\s+/g, ' ').slice(0, 120),
}));
if (shot) await page.screenshot({ path: shot });
console.log(JSON.stringify({ summary, errors: errors.slice(0, 12), failed: failed.slice(0, 12) }, null, 1));
await browser.close();