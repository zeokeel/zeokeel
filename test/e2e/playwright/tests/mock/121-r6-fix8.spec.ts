// r6 复验 2 修复包 fix8（ADR-376；修 r6-rewalk2 X1、X2、X3、X6）：
// X1 手机深色模式下 NoticeBar（"我的文件"顶部提示条等）不再是浅色块，底色走设计令牌；
// X2 出现新的确认时，侧栏"待我处理"角标立即增加（不等 30 秒轮询、不用刷新）；
// X3 停止后自动标题生成完毕，侧栏会话标题实时更新；
// X6 处理过程行的附注与标题同一段文字，" · " 间距一致，措辞中性 "其中 N 步出错"。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installMySkills, personalSkill } from '../../mock/mySkills.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` })
}

const C = '0193a5c0-0000-7000-8000-00000000c001'
const FILES = [
  { path: 'outputs/月度汇总.xlsx', content: 'xlsx', mime: 'application/octet-stream', role: 'deliverable' as const },
  { path: `.zeokeel/work/${C}/tmp.csv`, content: 'a\n', mime: 'text/csv', role: 'process' as const },
  { path: 'step1_clean.py', content: 'print(1)\n', mime: 'text/x-python', role: 'process' as const, legacy: true },
]

/** 亮度（0–255）：深色模式下的提示条底色应是深色。 */
const luminance = (rgb: string) => {
  const [r = 0, g = 0, b = 0] = (rgb.match(/\d+/g) ?? []).map(Number)
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

for (const dark of [true, false]) {
  test(`员工 · 手机 375（${dark ? '深色' : '浅色'}）："我的文件"顶部提示条底色跟随主题 @mock`, async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context, { files: FILES })
    if (dark) backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
    await page.setViewportSize({ width: 375, height: 812 })
    await loginAs('sales1')
    await page.goto('/m/assistant/files')
    const hint = page.locator('[data-zk="m-files-tidy-hint"]')
    await expect(hint).toBeVisible()
    await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', dark ? 'dark' : 'light')
    const bg = await hint.evaluate((el) => getComputedStyle(el).backgroundColor)
    const fg = await hint.evaluate((el) => getComputedStyle(el).color)
    if (dark) {
      expect(luminance(bg)).toBeLessThan(60) // 深蓝底，不再是 #d0e4ff 浅蓝块
      expect(luminance(fg)).toBeGreaterThan(140)
    } else {
      expect(luminance(bg)).toBeGreaterThan(200)
    }
    await shot(page, `fix8-01-m-files-notice-${dark ? 'dark' : 'light'}-375`)
  })
}

const STEPS = ['统计质数个数', '写报告', '交付报告'].map((title) => ({
  title,
  gate: title === '交付报告' ? ('confirm' as const) : ('auto' as const),
}))

for (const { dark, who } of [
  { dark: false, who: 'sales1' as const },
  { dark: true, who: 'admin' as const },
]) {
  test(`${who === 'admin' ? '管理员' : '员工'} · 桌面（${dark ? '深色' : '浅色'}）：出现新的确认时，待我处理角标立即增加 @mock`, async ({
    page,
    context,
    backend,
    crm,
    loginAs,
  }) => {
    await installAssistant(backend, context)
    installMySkills(backend, {
      skills: [
        personalSkill(crm.users[who].id, { name: 'personal-24b52a5238fe', title: '质数统计报告', steps: STEPS }),
      ],
    })
    // 待我处理：1 件待办；助理开始干活后多一张确认
    backend.on('platform.me.pending', () => {
      const waiting = backend.callsOf('platform.assistant.personal.chat').length > 0 ? 1 : 0
      return {
        total: waiting + 1,
        assistant: { count: 0, items: [] },
        confirmations: { count: waiting, items: [] },
        todos: { count: 1, approvals: 1, items: [] },
        browser: { count: 0 },
      }
    })
    if (dark) backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs(who)
    await page.goto('/assistant')
    const count = page.locator('[data-zk="ai-pending-count"]')
    await expect(count).toHaveText('1')
    await page.locator('[data-zk="assistant-input"]').fill('按质数报告技能做一份报告')
    await page.locator('[data-action="assistant-send"]').click()
    await expect(page.locator('[data-zk="assistant-confirm-card"]')).toBeVisible({ timeout: 15_000 })
    await expect(count).toHaveText('2', { timeout: 3_000 })
    await shot(page, `fix8-02-pending-up-${who}-${dark ? 'dark' : 'light'}-1440`)
  })
}

test('员工 · 桌面：停止后自动标题生成完毕，侧栏标题实时更新 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('帮我写一份本周销售长报告，越详细越好')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-assistant"]')).toContainText('本周销售周报', { timeout: 8000 })
  await page.locator('[data-action="assistant-stop"]').click()
  await expect(page.locator('[data-zk="chat-stopped"]')).toHaveText('已停止')
  const row = page.locator('[data-zk="assistant-conversation-item"]').first()
  // 标题在后台生成（模拟约 1.5 秒后写入）；不刷新页面，侧栏换成简短标题
  await expect(row).toContainText('帮我写一份本周销售长报告，越详细越好')
  await expect(row).not.toContainText('越详细越好', { timeout: 10_000 })
  await expect(row).toContainText('写一份本周销售长报告')
  await shot(page, 'fix8-03-stopped-title-1440')
})

test('员工 · 桌面与手机：处理过程附注间距一致、措辞中性 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('检查文档环境，重试一步也没关系')
  await page.locator('[data-action="assistant-send"]').click()
  const proc = page.locator('[data-zk="chat-process"]').last()
  await expect(proc).toHaveAttribute('data-status', 'done', { timeout: 15_000 })
  const label = proc.locator('[data-zk="chat-process-label"]')
  await expect(label).toHaveText(/^处理过程 · 2 步( · 处理 \d+ 秒)? · 其中 1 步出错$/)
  await expect(proc).not.toContainText('重试')
  // 附注与标题之间只有文字里的空格：与前一段文字之间没有额外的弹性间隙
  const gap = await label.evaluate((el) => {
    const note = el.querySelector('[data-zk="chat-process-retried"]')
    return note ? getComputedStyle(note).marginInlineStart : 'missing'
  })
  expect(gap).toBe('0px')
  const color = await proc.locator('[data-zk="chat-process-retried"]').evaluate((el) => getComputedStyle(el).color)
  expect(luminance(color)).toBeGreaterThan(80) // 灰色，不是红色
  await shot(page, 'fix8-04-process-note-1440')

  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('检查文档环境，重试一步也没关系')
  await page.locator('[data-action="m-assistant-send"]').click()
  const m = page.locator('[data-zk="m-chat-process"]').last()
  await expect(m).toHaveAttribute('data-status', 'done', { timeout: 15_000 })
  await expect(m.locator('.m-process-label')).toHaveText(/^处理过程 · 2 步( · 处理 \d+ 秒)? · 其中 1 步出错$/)
  await page.evaluate(() => window.scrollTo(0, 0))
  await shot(page, 'fix8-05-m-process-note-dark-375')
})
