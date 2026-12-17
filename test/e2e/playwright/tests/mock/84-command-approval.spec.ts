// 命令审批与外部内容标记（ADR-241～243）：本地命令（python 计算、cat 文件）不弹审批；curl 外部网站后再执行命令
// 弹按钮式审批卡（允许执行 / 不执行 / 本次对话内都允许）；选 "本次对话内都允许" 后右侧可查看并撤销，同一对话再联网不再询问。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function send(page: Page, text: string) {
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

test('本地命令不弹审批：python 计算写文件、cat 文件、查 node 版本一次完成 @mock', async ({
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
  await send(page, '用 python 计算 1 到 100 的和写到 sum.txt，然后告诉我 node 版本')
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat).toContainText('5050', { timeout: 15_000 })
  await expect(page.locator('[data-zk="command-approval-card"]')).toHaveCount(0)
  await expect(chat.locator('[data-code="origin_changed"]')).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('单选')
})

test('联网后执行命令弹按钮式审批卡；"本次对话内都允许" 可在 "本对话" 抽屉查看与撤销 @mock', async ({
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
  await send(page, '用 curl 打开 example.com 网页，告诉我标题')
  const card = page.locator('[data-zk="command-approval-card"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  // 一句话原因、命令只显示一次、三个按钮；没有表单字样
  await expect(card).toContainText('助理想执行一条命令')
  await expect(card.locator('[data-zk="command-approval-reason"]')).toHaveText(
    '命令访问过网络，内容可能来自外部网站，请确认后再继续。',
  )
  await expect(card.locator('[data-zk="answer-command"]')).toHaveText('grep -o "<title>.*</title>" page.html')
  await expect(card.getByText('page.html', { exact: false })).toHaveCount(1)
  await expect(card.locator('[data-action="command-allow"]')).toHaveText('允许执行')
  await expect(card.locator('[data-action="command-deny"]')).toHaveText('不执行')
  await expect(card.locator('[data-action="command-allow-session"]')).toHaveText('本次对话内都允许')
  for (const word of ['单选', '提交回答']) await expect(card).not.toContainText(word)
  await expect(card.locator('input[type="radio"]')).toHaveCount(0)
  // 对话里讲清原因
  await expect(page.locator('[data-code="origin_changed"]')).toContainText('命令访问过网络')
  await shot(page, '01-command-approval-card')

  await card.locator('[data-action="command-allow-session"]').click()
  await expect(card).toHaveAttribute('data-answered', 'true')
  await expect(card).toContainText('已允许本次对话内的命令')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('Example Domain', { timeout: 15_000 })
  // "本对话" 抽屉（ADR-425，取代原右侧栏）：本对话已允许助理直接执行命令
  const openContext = page.locator('[data-zk="shell-pagebar"] [data-action="assistant-open-right"]')
  await openContext.click()
  const rule = page.locator('.ant-drawer [data-zk="assistant-command-rule"]')
  await expect(rule).toBeVisible()
  await expect(rule).toContainText('修改数据仍会请你确认')
  await shot(page, '02-command-rule-panel')
  await page.keyboard.press('Escape')
  await expect(rule).toBeHidden()

  // 同一对话再联网：不再询问
  await send(page, '再打开一次网页看看标题')
  await expect(page.locator('[data-zk="chat-entries"]').getByText('网页标题是 Example Domain。')).toHaveCount(2, {
    timeout: 15_000,
  })
  await expect(page.locator('[data-zk="command-approval-card"]:not([data-answered])')).toHaveCount(0)

  // 撤销后再联网：重新询问
  await openContext.click()
  await rule.locator('[data-action="assistant-command-rule-revoke"]').click()
  await expect(rule).toHaveCount(0)
  await page.keyboard.press('Escape')
  await send(page, '第三次打开网页')
  await expect(page.locator('[data-zk="command-approval-card"]:not([data-answered])')).toHaveCount(1, {
    timeout: 15_000,
  })
  await page.locator('[data-zk="command-approval-card"]:not([data-answered]) [data-action="command-deny"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('没有执行这条命令', { timeout: 15_000 })
})

test('写操作确认在对话里是按钮式卡片：允许执行 / 不执行，显示应用 · 操作 @mock', async ({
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
  await send(page, '帮我新建客户华东精密')
  const confirmCard = page.locator('[data-zk="assistant-confirm-card"]')
  await expect(confirmCard).toBeVisible()
  await expect(confirmCard.locator('[data-zk="confirm-inline-head"]')).toContainText('新建客户')
  await expect(confirmCard.locator('[data-action="approve"]')).toHaveText('允许执行')
  await expect(confirmCard.locator('[data-action="reject"]')).toHaveText('不执行')
  await expect(confirmCard.locator('.ant-descriptions-bordered')).toHaveCount(0)
  await shot(page, '03-inline-confirm-card')
  await confirmCard.locator('[data-action="approve"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('已新建客户「华东精密」', { timeout: 15_000 })
})
