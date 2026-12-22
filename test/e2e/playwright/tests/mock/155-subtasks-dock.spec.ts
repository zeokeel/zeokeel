// 子任务与计划不再混在对话流里（ADR-501）：
// - 计划固定在输入框上方，默认折叠为一行（"计划 · 已完成 1/3 · 当前步骤"）；
// - 子任务与后台命令在顶栏右侧按钮（"子任务 2 · 1 进行中"），点开右侧抽屉看状态与结论；
// - 对话里 "派出子任务" 步骤下列出各子任务的状态与结论，可打开子任务的过程；对话流里的计划卡只留一行。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (!SHOTS) return
  await page.waitForTimeout(500) // 等抽屉 / 展开动画结束再截图
  await page.screenshot({ path: `${SHOTS}/${name}.png` })
}

test('员工：计划固定在输入框上方，子任务在顶栏按钮与右侧抽屉，派出子任务步骤下也列出 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('并行调研一下今天的情况')
  await page.locator('[data-action="assistant-send"]').click()

  const dock = page.locator('[data-zk="work-dock"]')
  const plan = dock.locator('[data-zk="dock-plan"]')
  await expect(plan).toContainText('已完成 1/3', { timeout: 15_000 })
  await expect(plan).toContainText('并行派出子任务收集信息')
  await expect(plan).not.toContainText('汇总成简报')
  await shot(page, 'dock-01-collapsed')
  await plan.locator('[data-action="dock-plan-toggle"]').click()
  await expect(plan).toContainText('汇总成简报')

  await shot(page, 'dock-02-plan-expanded')

  // 子任务与后台命令：顶栏右侧按钮，点开右侧抽屉
  await expect(dock.locator('[data-zk="chat-subtask"]')).toHaveCount(0)
  const chip = page.locator('[data-action="assistant-open-work"]')
  await expect(chip).toContainText('子任务 2')
  await expect(chip).toContainText('1 进行中')
  await chip.click()
  const panel = page.locator('[data-zk="work-panel"]')
  await expect(panel.locator('[data-zk="chat-subtask"]')).toHaveCount(2)
  await expect(panel).toContainText('今日科技要闻 3 条')
  await shot(page, 'dock-04-work-drawer')
  await page.keyboard.press('Escape')
  await expect(panel).toBeHidden()

  // 固定栏在输入框正上方
  const dockBox = await dock.boundingBox()
  const inputBox = await page.locator('[data-zk="assistant-input"]').boundingBox()
  expect(dockBox && inputBox && dockBox.y + dockBox.height <= inputBox.y).toBeTruthy()

  // 对话流：进行中不重复显示计划卡；派出子任务步骤下有子任务列表与结论
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat.locator('[data-zk="chat-plan"]')).toHaveCount(0)
  const process = chat.locator('[data-zk="chat-process"]').first()
  if ((await process.count()) > 0 && (await process.locator('[data-action="assistant-process-toggle"]').count()) > 0) {
    const toggle = process.locator('[data-action="assistant-process-toggle"]')
    if ((await toggle.getAttribute('aria-expanded')) === 'false') await toggle.click()
  }
  const subs = chat.locator('[data-zk="chat-subtasks"]')
  await expect(subs).toContainText('今日科技要闻 3 条')
  await subs.scrollIntoViewIfNeeded()
  await shot(page, 'dock-03-thread-subtasks')
  await expect(subs.locator('a', { hasText: '查看过程' }).first()).toHaveAttribute('href', /\/assistant\/tasks\//)
})
